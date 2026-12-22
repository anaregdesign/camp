// Package workerpool schedules bounded background operations in one process.
// A host registers tasks, runs its pool once and joins it before closing clients.
// A step owns all work until it returns. Never detach charged work from a step.
package workerpool

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Limits bound simultaneous work, wake notifications, and registered tasks.
type Limits struct {
	Workers, Streams, Controls, Queue, Registrations int
	// Receivers bounds independent long-lived readers. Zero disables them.
	Receivers int
	Bytes     int64
}

func DefaultLimits() Limits {
	return Limits{Workers: 8, Receivers: 2, Streams: 4, Controls: 4, Queue: 1024, Registrations: 65536, Bytes: 256 << 20}
}

// Cost is reserved as a unit. A task without any slot charges uses one worker.
type Cost struct {
	Workers, Streams, Controls int
	// Receivers must be one for a long-lived multiplexed source. It must
	// charge positive Bytes and no other slots. Use WithWorker to process.
	Receivers int
	Bytes     int64
}

// Task has a globally unique ID within its pool. Path groups peers at each
// round-robin level. Steps must be bounded and observe context cancellation.
type Task struct {
	ID   string
	Path []string
	Cost Cost
	Step func(context.Context) Result
}

// Result reports scheduling hints. Next is a requested check. RetryAt delays
// even an explicit wake. Set More for retryable work. Err terminates the pool.
type Result struct {
	More          bool
	Next, RetryAt time.Time
	Err           error
}

var (
	ErrStopped = errors.New("workerpool: pool stopped")
	ErrUnknown = errors.New("workerpool: unknown task")
	ErrStarted = errors.New("workerpool: pool already started")
)

// Stats is a point-in-time snapshot of live reservations.
type Stats struct {
	Used                                 Cost
	Registered, Running, Pending, Queued int
	Ready                                bool
}

type Pool struct {
	receiverBytes, largestBytes   int64
	receiverCount                 int
	mu                            sync.Mutex
	limits                        Limits
	tasks                         map[string]*entry
	root                          group
	timers                        deadlines
	used                          Cost
	active, pending               int
	running, draining             bool
	ctx                           context.Context
	cancel                        context.CancelFunc
	err                           error
	started, done, signal, sealed chan struct{}
}

func New(l Limits) (*Pool, error) {
	if l.Receivers < 0 {
		return nil, errors.New("workerpool: negative receiver limit")
	}
	if l.Workers <= 0 || l.Streams <= 0 || l.Controls <= 0 || l.Bytes <= 0 || l.Queue <= 0 || l.Registrations <= 0 {
		return nil, errors.New("workerpool: ordinary limits must be positive")
	}
	return &Pool{limits: l, tasks: map[string]*entry{}, started: make(chan struct{}), done: make(chan struct{}), sealed: make(chan struct{}), signal: make(chan struct{}, min(l.Queue, l.Registrations))}, nil
}

func (p *Pool) Started() <-chan struct{} { return p.started }
func (p *Pool) Done() <-chan struct{}    { return p.done }
func (p *Pool) Ready() bool              { p.mu.Lock(); defer p.mu.Unlock(); return p.live() }
func (p *Pool) live() bool               { return p.running && !p.draining && p.ctx.Err() == nil }
func (p *Pool) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return Stats{Used: p.used, Registered: len(p.tasks), Running: p.active, Pending: p.pending, Queued: len(p.signal), Ready: p.live()}
}

// Register schedules one initial step at startup. No goroutine is created.
func (p *Pool) Register(t Task) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.draining {
		return ErrStopped
	}
	if p.running {
		return ErrStarted
	}
	if len(p.tasks) >= p.limits.Registrations || t.ID == "" || t.Step == nil || p.tasks[t.ID] != nil {
		return fmt.Errorf("workerpool: invalid, duplicate or excess task %q", t.ID)
	}
	c := &t.Cost
	if c.Workers == 0 && c.Streams == 0 && c.Controls == 0 && c.Receivers == 0 {
		c.Workers = 1
	}
	if c.Receivers < 0 || c.Workers < 0 || c.Streams < 0 || c.Controls < 0 || c.Bytes < 0 || !p.available().fits(*c) {
		return fmt.Errorf("workerpool: invalid or unschedulable task %q", t.ID)
	}
	// Check remaining capacity before committing registration metadata.
	// All resident windows plus any one ordinary task must fit. Concurrent
	// steps still reserve their actual resources in claim.
	free := p.limits.Bytes - p.receiverBytes
	if c.Receivers != 0 {
		if c.Receivers != 1 || c.Workers != 0 || c.Streams != 0 || c.Controls != 0 ||
			c.Bytes == 0 || p.receiverCount >= p.limits.Receivers || c.Bytes > free-p.largestBytes {
			return fmt.Errorf("workerpool: invalid or unschedulable receiver %q", t.ID)
		}
		p.receiverCount++
		p.receiverBytes += c.Bytes
	} else {
		if c.Bytes > free {
			return fmt.Errorf("workerpool: task %q cannot fit alongside receivers", t.ID)
		}
		p.largestBytes = max(p.largestBytes, c.Bytes)
	}
	g := &p.root
	for _, k := range t.Path {
		if g.children == nil {
			g.children = map[string]*group{}
		}
		if g.children[k] == nil {
			g.children[k] = &group{node: node{parent: g}}
			g.children[k].node.group = g.children[k]
		}
		g = g.children[k]
	}
	e := &entry{step: t.Step, id: t.ID, cost: *c, pending: true, index: -1}
	e.node = node{parent: g, entry: e}
	p.tasks[t.ID] = e
	p.pending++
	e.node.activate()
	return nil
}

func (p *Pool) notify() {
	select {
	case p.signal <- struct{}{}:
	default:
	}
}

// Wake coalesces notifications, including those received during a step.
func (p *Pool) Wake(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.draining {
		return ErrStopped
	}
	e := p.tasks[id]
	if e == nil {
		return ErrUnknown
	}
	if !e.pending {
		e.pending = true
		p.pending++
		if e.run == nil {
			p.schedule(e, time.Now())
			p.notify()
		}
	}
	return nil
}

func (p *Pool) schedule(e *entry, now time.Time) {
	if e.index >= 0 {
		heap.Remove(&p.timers, e.index)
	}
	if p.draining || (!e.pending && e.next.IsZero()) {
		return
	}
	e.at = e.retry
	if !e.pending && e.next.After(e.at) {
		e.at = e.next
	}
	if e.at.After(now) {
		heap.Push(&p.timers, e)
	} else {
		e.node.activate()
	}
}

// Quiescing is closed when the pool stops admitting work, including on Drain.
// An active callback may use this signal to end a bounded idle wait early.
func (p *Pool) Quiescing() <-chan struct{} { return p.sealed }

// Quiesce stops admission without cancelling admitted steps. Wait for Done
// before handing off borrowed resources. Drain can still request cancellation.
func (p *Pool) Quiesce() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seal()
}

func (p *Pool) seal() {
	if p.draining {
		return
	}
	p.draining = true
	close(p.sealed)
	if !p.running {
		close(p.started)
		close(p.done)
		return
	}
	p.notify()
}

func (p *Pool) stop(err error) {
	p.seal()
	if p.running {
		if p.err == nil {
			p.err = err
		}
		p.cancel()
	}
}

// Drain immediately ends admission and requests cancellation. Wait on Done
// or wait for Run to return before releasing a borrowed resource.
func (p *Pool) Drain() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stop(nil)
}

// Run joins every step, even on failure. A pool is single-use.
func (p *Pool) Run(parent context.Context) error {
	p.mu.Lock()
	if p.draining {
		p.mu.Unlock()
		return ErrStopped
	}
	if p.running {
		p.mu.Unlock()
		return ErrStarted
	}
	p.ctx, p.cancel = context.WithCancel(parent)
	p.running = true
	close(p.started)
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		if p.ctx.Err() != nil {
			p.stop(nil)
		}
		if p.draining {
			if p.active == 0 {
				p.cancel()
				close(p.done)
				err := p.err
				p.mu.Unlock()
				return err
			}
			p.mu.Unlock()
			<-p.signal
			p.mu.Lock()
			continue
		}
		now := time.Now()
		for len(p.timers) > 0 && !p.timers[0].at.After(now) {
			heap.Pop(&p.timers).(*entry).node.activate()
		}
		free := p.available()
		e := p.root.take(&free, free)
		if e != nil {
			if e.wait != nil {
				e.run.borrowed = true
				p.used.Workers++
				close(e.wait)
				e.wait = nil
			} else {
				r := p.claim(e, now)
				go r.execute()
			}
			p.mu.Unlock()
			p.mu.Lock()
			continue
		}
		var alarm <-chan time.Time
		if len(p.timers) > 0 {
			timer.Reset(time.Until(p.timers[0].at))
			alarm = timer.C
		}
		p.mu.Unlock()
		select {
		case <-p.ctx.Done():
		case <-alarm:
		case <-p.signal:
		}
		p.mu.Lock()
	}
}

func (p *Pool) claim(e *entry, now time.Time) *invocation {
	r := &invocation{p: p, e: e}
	e.run = r
	if e.pending {
		p.pending--
		e.pending = false
	}
	if !e.next.After(now) {
		e.next = time.Time{}
	}
	p.active++
	p.used.add(e.cost, 1)
	return r
}

type invocation struct {
	p        *Pool
	e        *entry
	borrowed bool
}
type key struct{}

func (r *invocation) execute() {
	var res Result
	defer func() {
		if v := recover(); v != nil {
			res.Err = fmt.Errorf("panic: %v", v)
		}
		r.finish(res)
	}()
	res = r.e.step(context.WithValue(r.p.ctx, key{}, r))
}

func (r *invocation) finish(result Result) {
	p, e := r.p, r.e
	p.mu.Lock()
	defer p.mu.Unlock()
	if e.run != r {
		return
	}
	e.run = nil
	p.active--
	p.used.add(e.cost, -1)
	if result.Err != nil && p.ctx.Err() == nil {
		p.stop(fmt.Errorf("task %q: %w", e.id, result.Err))
	}
	if !e.pending && result.More {
		p.pending++
		e.pending = true
	}
	if !result.Next.IsZero() && (e.next.IsZero() || result.Next.Before(e.next)) {
		e.next = result.Next
	}
	e.retry = result.RetryAt
	p.schedule(e, time.Now())
	p.notify()
}

// WithWorker upgrades a stream, receiver or control step for synchronous work after
// receipt. The step retains its existing reservations while waiting. The
// supplied context must descend from the live step. Do not call concurrently.
func WithWorker(ctx context.Context, fn func(context.Context) Result) Result {
	r, ok := ctx.Value(key{}).(*invocation)
	if !ok || fn == nil {
		return Result{Err: errors.New("workerpool: invalid worker request")}
	}
	p, e := r.p, r.e
	p.mu.Lock()
	if e.run != r || r.borrowed || e.wait != nil || e.cost.Workers != 0 {
		p.mu.Unlock()
		return Result{Err: errors.New("workerpool: invalid or nested worker request")}
	}
	if !p.live() {
		p.mu.Unlock()
		return Result{}
	}
	wait := make(chan struct{})
	e.wait = wait
	e.node.activate()
	p.notify()
	p.mu.Unlock()
	select {
	case <-ctx.Done():
	case <-p.ctx.Done():
	case <-p.sealed:
	case <-wait:
	}
	p.mu.Lock()
	if !r.borrowed {
		e.node.remove()
		e.wait = nil
		retry := p.live()
		p.notify()
		p.mu.Unlock()
		return Result{More: retry}
	}
	p.mu.Unlock()
	defer func() { p.mu.Lock(); p.used.Workers--; r.borrowed = false; p.notify(); p.mu.Unlock() }()
	if p.ctx.Err() != nil {
		return Result{}
	}
	if ctx.Err() != nil {
		return Result{More: true}
	}
	return fn(ctx)
}
