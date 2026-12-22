package workerpool

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func small(t *testing.T) *Pool {
	t.Helper()
	p, err := New(Limits{Workers: 1, Streams: 1, Controls: 1, Receivers: 1, Queue: 1, Registrations: 10, Bytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func add(t *testing.T, p *Pool, x Task) {
	t.Helper()
	if err := p.Register(x); err != nil {
		t.Fatal(err)
	}
}
func start(p *Pool) <-chan error {
	err := make(chan error, 1)
	go func() { err <- p.Run(context.Background()) }()
	<-p.Started()
	return err
}

func TestChecks(t *testing.T) {
	if _, err := New(Limits{}); err == nil {
		t.Fatal("zero limits")
	}
	p := small(t)
	step := func(context.Context) Result { return Result{} }
	for i, c := range []Cost{{Workers: -1}, {Workers: 2}, {Streams: 2}, {Bytes: 1025}, {Controls: 2}, {Bytes: -1}} {
		if p.Register(Task{ID: fmt.Sprint(i), Step: step, Cost: c}) == nil {
			t.Fatal(c)
		}
	}
	x := Task{ID: "x", Step: step}
	add(t, p, x)
	if p.Register(x) == nil || p.Wake("missing") != ErrUnknown {
		t.Fatal("registration")
	}
	p.Drain()
	p.Drain()
	<-p.Started()
	<-p.Done()
	if p.Ready() || p.Run(context.Background()) != ErrStopped || p.Wake("x") != ErrStopped {
		t.Fatal("drain")
	}
}

func TestRotation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := small(t)
		var trace []string
		for _, name := range []string{"A1", "A2", "B1", "B2"} {
			add(t, p, Task{ID: name, Path: []string{name[:1], "group"}, Step: func(context.Context) Result {
				trace = append(trace, name)
				if len(trace) == 8 {
					p.Drain()
				}
				return Result{More: true}
			}})
		}
		if err := p.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if strings.Join(trace, " ") != "A1 B1 A2 B2 A1 B1 A2 B2" {
			t.Fatal(trace)
		}
	})
}

func TestWakeDuringStepAndDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := small(t)
		base := time.Now()
		var count atomic.Int64
		add(t, p, Task{ID: "A", Step: func(ctx context.Context) Result {
			count.Add(1)
			switch count.Load() {
			case 1:
				for range 20 {
					if err := p.Wake("A"); err != nil {
						t.Error(err)
					}
				}
				return Result{Next: base.Add(10 * time.Second), RetryAt: base.Add(5 * time.Second)}
			case 2:
				return Result{Next: base.Add(30 * time.Second)}
			case 3:
				return Result{Next: base.Add(20 * time.Second)}
			}
			return Result{}
		}})
		done := start(p)
		for second := 0; second < 26; second++ {
			synctest.Wait()
			want := 1
			for _, n := range []int{5, 10, 20} {
				if n <= second {
					want++
				}
			}
			if !p.Ready() || int(count.Load()) != want {
				t.Fatalf("second %d got %d want %d", second, count.Load(), want)
			}
			if second == 4 {
				p.Wake("A")
			}
			time.Sleep(time.Second)
		}
		p.Drain()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestUpgradeAndCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := small(t)
		recv := make(chan struct{})
		release := make(chan struct{})
		add(t, p, Task{ID: "stream", Cost: Cost{Streams: 1, Bytes: 1024}, Step: func(ctx context.Context) Result {
			<-recv
			return WithWorker(ctx, func(ctx context.Context) Result {
				if p.Stats().Used != (Cost{Workers: 1, Streams: 1, Bytes: 1024}) {
					t.Error(p.Stats())
				}
				<-ctx.Done()
				<-release
				return Result{}
			})
		}})
		var ran atomic.Bool
		add(t, p, Task{ID: "both", Cost: Cost{Workers: 1, Streams: 1}, Step: func(context.Context) Result { ran.Store(true); return Result{} }})
		done := start(p)
		synctest.Wait()
		if p.Stats().Used.Workers != 0 {
			t.Fatal("idle reader held worker")
		}
		close(recv)
		synctest.Wait()
		p.Drain()
		synctest.Wait()
		if p.Ready() || p.Stats().Used.Workers != 1 || ran.Load() {
			t.Fatal("released early", p.Stats())
		}
		close(release)
		if err := <-done; err != nil || p.Stats().Used != (Cost{}) {
			t.Fatal(err, p.Stats())
		}
	})
}

func TestFatalAndPanic(t *testing.T) {
	for _, crash := range []bool{false, true} {
		p := small(t)
		add(t, p, Task{ID: "failed", Step: func(context.Context) Result {
			if crash {
				panic("failure")
			}
			return Result{Err: errors.New("failure")}
		}})
		add(t, p, Task{ID: "blocked", Step: func(context.Context) Result { t.Error("admitted during drain"); return Result{} }})
		if err := p.Run(t.Context()); err == nil || p.Ready() {
			t.Fatal("unexpected success")
		}
	}
}

func TestLargeReservation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := DefaultLimits()
		l.Workers = 2
		p, _ := New(l)
		ch := make(chan struct{})
		add(t, p, Task{ID: "small", Step: func(context.Context) Result { <-ch; return Result{More: true} }})
		add(t, p, Task{ID: "large", Cost: Cost{Workers: 2}, Step: func(context.Context) Result { p.Drain(); return Result{} }})
		add(t, p, Task{ID: "later", Step: func(context.Context) Result { t.Error("bypassed large"); return Result{} }})
		done := start(p)
		synctest.Wait()
		close(ch)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

// Compare production state changes and the ready index with the Lean oracle.
func TestOracle(t *testing.T) {
	golden, err := os.ReadFile("testdata/eligibility.txt")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(time.Hour)
	tick := func(i int) time.Time {
		if i == 0 {
			return time.Time{}
		}
		return base.Add(time.Duration(i) * time.Second)
	}
	var got strings.Builder
	for wakes := range 3 {
		for _, more := range []bool{false, true} {
			for _, failed := range []bool{false, true} {
				for _, next := range []int{0, 1, 2} {
					for _, retry := range []int{0, 1, 3} {
						for _, old := range []int{0, 1, 4} {
							p := small(t)
							add(t, p, Task{ID: "t", Step: func(context.Context) Result { return Result{} }})
							e := p.tasks["t"]
							e.next = tick(old)
							e.node.remove()
							p.ctx = context.Background()
							r := p.claim(e, tick(1))
							for range wakes {
								p.Wake("t")
							}
							res := Result{More: more, Next: tick(next), RetryAt: tick(retry)}
							if failed {
								res.Err = errors.New("failed")
							}
							r.finish(res)
							r.finish(Result{More: true})
							for k := 1; k <= 4; k++ {
								p.schedule(e, tick(k))
								if e.node.elem != nil {
									got.WriteByte('1')
								} else {
									got.WriteByte('0')
								}
							}
							got.WriteByte('\n')
						}
					}
				}
			}
		}
	}
	if got.String() != string(golden) {
		t.Fatal("scheduler diverged from Lean oracle")
	}
}

func TestOverflowAndStaleCompletion(t *testing.T) {
	p := small(t)
	for i := range 10 {
		add(t, p, Task{ID: fmt.Sprint(i), Step: func(ctx context.Context) Result { return Result{} }})
	}
	if p.Register(Task{ID: "extra", Step: func(context.Context) Result { return Result{} }}) == nil {
		t.Fatal("metadata limit")
	}
	p.ctx = context.Background()
	now := time.Now()
	var previous *invocation
	for range 10 {
		free := p.available()
		e := p.root.take(&free, free)
		r := p.claim(e, now)
		if previous != nil {
			previous.finish(Result{Err: errors.New("stale")})
		}
		if p.draining || p.Stats().Used.Workers != 1 {
			t.Fatal("incorrect charge")
		}
		r.finish(Result{})
		previous = r
	}
	for i := range 10 {
		if err := p.Wake(fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	if s := p.Stats(); s.Queued != 1 || s.Pending != 10 {
		t.Fatal(s)
	}
	e := p.tasks["9"]
	e.node.remove()
	r := p.claim(e, now)
	previous.finish(Result{Err: errors.New("late")})
	if e.run != r || p.draining || p.Stats().Used.Workers != 1 {
		t.Fatal("stale run released a new reservation")
	}
	r.finish(Result{})
	for i := range 9 {
		free := p.available()
		if n := p.root.take(&free, free); n == nil || n.id != fmt.Sprint(i) {
			t.Fatal("lost task at overflow", i)
		}
	}
}
