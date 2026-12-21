package workerpool

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"testing/synctest"
)

func signalled(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// The oracle observes each prefix, including the gap between cancellation
// and the callback's actual return. F after completion is a no-op.
func TestShutdownOracle(t *testing.T) {
	raw, err := os.ReadFile("testdata/shutdown.txt")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 27 {
		t.Fatal(len(lines))
	}
	for _, line := range lines {
		synctest.Test(t, func(t *testing.T) {
			p := small(t)
			hold := make(chan struct{})
			scope := make(chan context.Context, 1)
			add(t, p, Task{ID: "job", Step: func(ctx context.Context) Result {
				scope <- ctx
				<-hold
				return Result{}
			}})
			end := start(p)
			ctx := <-scope
			ops, _, _ := strings.Cut(line, " ")
			got := ops
			for _, op := range ops {
				switch op {
				case 'Q':
					p.Quiesce()
				case 'D':
					p.Drain()
				case 'F':
					if !signalled(hold) {
						close(hold)
					}
				default:
					t.Fatal(op)
				}
				synctest.Wait()
				s := p.Stats()
				if signalled(p.Quiescing()) == s.Ready || s.Used.Workers != s.Running {
					t.Fatal(ops, s)
				}
				got += fmt.Sprintf(" %t/%d/%t/%t", s.Ready, s.Running, s.Running > 0 && ctx.Err() != nil, signalled(p.Done()))
			}
			if got != line {
				t.Errorf("got %s, want %s", got, line)
			}
			if !signalled(hold) {
				close(hold)
			}
			p.Drain()
			if err := <-end; err != nil {
				t.Error(err)
			}
		})
	}
}

func TestQuiesceUpgrade(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := small(t)
		hold := make(chan struct{})
		add(t, p, Task{ID: "worker", Step: func(ctx context.Context) Result {
			<-hold
			if ctx.Err() != nil {
				t.Error("interrupted during graceful stop")
			}
			return Result{More: true}
		}})
		add(t, p, Task{ID: "stream", Cost: Cost{Streams: 1}, Step: func(ctx context.Context) Result {
			return WithWorker(ctx, func(context.Context) Result { t.Error("late grant"); return Result{} })
		}})
		end := start(p)
		synctest.Wait()
		if p.Stats().Running != 2 {
			t.Fatal("missing waiter")
		}
		if err := p.Wake("worker"); err != nil {
			t.Fatal(err)
		}
		p.Quiesce()
		synctest.Wait()
		if p.Wake("worker") != ErrStopped || p.Register(Task{}) != ErrStopped || p.Stats().Running != 1 || signalled(p.Done()) {
			t.Fatal(p.Stats())
		}
		close(hold)
		if err := <-end; err != nil || !signalled(p.Done()) || p.Stats().Used != (Cost{}) {
			t.Fatal(err, p.Stats())
		}
	})
}

func TestQuiesceBeforeRun(t *testing.T) {
	p := small(t)
	p.Quiesce()
	p.Quiesce()
	p.Drain()
	if !signalled(p.Started()) || !signalled(p.Quiescing()) || !signalled(p.Done()) || p.Run(t.Context()) != ErrStopped {
		t.Fatal("activation after stop")
	}
}

func TestEscalationDuringQuiesce(t *testing.T) {
	for _, fatal := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			p := small(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			failure := errors.New("failed during shutdown")
			add(t, p, Task{ID: "worker", Step: func(ctx context.Context) Result {
				<-ctx.Done()
				return Result{}
			}})
			if fatal {
				add(t, p, Task{ID: "stream", Cost: Cost{Streams: 1}, Step: func(context.Context) Result {
					<-p.Quiescing()
					return Result{Err: failure}
				}})
			}
			end := make(chan error, 1)
			go func() { end <- p.Run(ctx) }()
			synctest.Wait()
			p.Quiesce()
			if !fatal {
				cancel()
			}
			if err := <-end; errors.Is(err, failure) != fatal || (!fatal && err != nil) {
				t.Fatal(err)
			}
		})
	}
}

// Race notification with the barrier while the only worker is in use.
// Either Wake result is legal, but a second callback is forbidden.
func TestWakeAtQuiesce(t *testing.T) {
	p := small(t)
	entered := make(chan struct{})
	hold := make(chan struct{})
	add(t, p, Task{ID: "job", Step: func(context.Context) Result {
		close(entered)
		<-hold
		return Result{More: true}
	}})
	end := start(p)
	<-entered
	results := make(chan error, 16)
	for range cap(results) {
		go func() { results <- p.Wake("job") }()
	}
	p.Quiesce()
	for range cap(results) {
		if err := <-results; err != nil && err != ErrStopped {
			t.Error(err)
		}
	}
	close(hold)
	if err := <-end; err != nil {
		t.Fatal(err)
	}
}
