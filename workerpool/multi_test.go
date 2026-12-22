package workerpool

import (
	"context"
	"fmt"
	"math"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

func multiPool(t *testing.T, slots int, bytes int64) *Pool {
	t.Helper()
	l := DefaultLimits()
	l.Receivers, l.Workers, l.Queue, l.Bytes = slots, 1, 1, bytes
	p, err := New(l)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMultiReceiverOracle(t *testing.T) {
	raw, err := os.ReadFile("testdata/multi.txt")
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(rows) != 540 {
		t.Fatal(len(rows))
	}
	for i, line := range rows {
		rd := strings.NewReader(line)
		var r int
		var b, a, c, x int64
		if _, err := fmt.Fscan(rd, &r, &b, &a, &c, &x); err != nil {
			t.Fatal(err)
		}
		costs := []Cost{{Receivers: 1, Bytes: a}, {Receivers: 1, Bytes: c}, {Workers: 1, Bytes: x}}
		for _, order := range [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
			p := multiPool(t, r, b)
			for _, j := range order {
				var ok, slots int
				var resident, peak int64
				if _, err := fmt.Fscan(rd, &ok, &slots, &resident, &peak); err != nil {
					t.Fatal(err)
				}
				task := Task{ID: fmt.Sprint(j), Cost: costs[j], Step: func(context.Context) Result { return Result{} }}
				before := p.Stats()
				err := p.Register(task)
				if (err == nil) != (ok == 1) || p.receiverCount != slots || p.receiverBytes != resident || p.largestBytes != peak {
					t.Fatalf("row %d order %v task %d: got (%v,%d,%d,%d), want (%d,%d,%d,%d)", i, order, j, err, p.receiverCount, p.receiverBytes, p.largestBytes, ok, slots, resident, peak)
				}
				if err != nil && (p.Stats() != before || p.Wake(task.ID) != ErrUnknown) {
					t.Fatal("partial registration", i, order, j)
				}
			}
		}
		if rd.Len() != 0 {
			t.Fatal("unexpected data", i)
		}
	}
}

func TestReceiverOverflow(t *testing.T) {
	l := DefaultLimits()
	if l.Receivers != 2 {
		t.Fatal(l)
	}
	l.Receivers = -1
	if _, err := New(l); err == nil {
		t.Fatal("negative slots")
	}
	p := multiPool(t, 2, math.MaxInt64)
	f := func(context.Context) Result { return Result{} }
	add(t, p, Task{ID: "first", Cost: Cost{Receivers: 1, Bytes: math.MaxInt64 - 2}, Step: f})
	add(t, p, Task{ID: "ordinary", Cost: Cost{Bytes: 1}, Step: f})
	for _, n := range []int64{-1, 0, 2, 3, math.MaxInt64} {
		if p.Register(Task{ID: "second", Cost: Cost{Receivers: 1, Bytes: n}, Step: f}) == nil {
			t.Fatal(n)
		}
	}
	add(t, p, Task{ID: "second", Cost: Cost{Receivers: 1, Bytes: 1}, Step: f})
	if p.Stats().Registered != 3 || p.receiverBytes != math.MaxInt64-1 {
		t.Fatal("overflow")
	}
}

func TestReceiverScale(t *testing.T) {
	for _, slots := range []int{1, 2} {
		for _, n := range []int{1, 1000} {
			synctest.Test(t, func(t *testing.T) {
				p := multiPool(t, slots, 10)
				var visited atomic.Int32
				for i := range slots {
					opaque := make([]int, n)
					add(t, p, Task{ID: fmt.Sprint(i), Cost: Cost{Receivers: 1, Bytes: 3}, Step: func(context.Context) Result {
						for range opaque {
							visited.Add(1)
						}
						<-p.Quiescing()
						return Result{}
					}})
				}
				if p.Register(Task{ID: "extra", Cost: Cost{Receivers: 1, Bytes: 1}, Step: func(context.Context) Result { return Result{} }}) == nil {
					t.Fatal("excess reader")
				}
				end := start(p)
				synctest.Wait()
				if s := p.Stats(); s.Registered != slots || s.Running != slots || s.Used != (Cost{Receivers: slots, Bytes: int64(3 * slots)}) || int(visited.Load()) != n*slots {
					t.Fatal(s, visited.Load())
				}
				p.Quiesce()
				if err := <-end; err != nil || p.Stats().Used != (Cost{}) {
					t.Fatal(err, p.Stats())
				}
			})
		}
	}
}

// Hold the only Worker until both readers are queued. Wakes during the
// Upgrade must neither overlap a reader nor starve its peer or ordinary work.
func TestReceiverRotation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := multiPool(t, 2, 10)
		hold := make(chan struct{})
		var jobs atomic.Int32
		add(t, p, Task{ID: "job", Cost: Cost{Bytes: 4}, Step: func(context.Context) Result {
			n := jobs.Add(1)
			if n == 1 {
				<-hold
			}
			return Result{More: n < 32}
		}})
		var starts, work [2]atomic.Int32
		for i := range 2 {
			add(t, p, Task{ID: fmt.Sprint(i), Cost: Cost{Receivers: 1, Bytes: 3}, Step: func(ctx context.Context) Result {
				starts[i].Add(1)
				for range 32 {
					r := WithWorker(ctx, func(context.Context) Result {
						if s := p.Stats(); s.Used != (Cost{Receivers: 2, Workers: 1, Bytes: 6}) {
							t.Error(s)
						}
						work[i].Add(1)
						return Result{}
					})
					if r.Err != nil {
						return r
					}
				}
				<-p.Quiescing()
				return Result{}
			}})
		}
		end := start(p)
		synctest.Wait()
		for range 1000 {
			if err := p.Wake("0"); err != nil {
				t.Fatal(err)
			}
		}
		if s := p.Stats(); s.Used != (Cost{Receivers: 2, Workers: 1, Bytes: 10}) || s.Pending != 1 || s.Running != 3 {
			t.Fatal(s)
		}
		close(hold)
		synctest.Wait()
		if s := p.Stats(); s.Used != (Cost{Receivers: 2, Bytes: 6}) || jobs.Load() != 32 {
			t.Fatal(s, jobs.Load())
		}
		for i := range 2 {
			if starts[i].Load() != 1 || work[i].Load() != 32 {
				t.Fatal(i, starts[i].Load(), work[i].Load())
			}
		}
		p.Quiesce()
		if err := <-end; err != nil || p.Stats().Used != (Cost{}) {
			t.Fatal(err, p.Stats())
		}
	})
}

func TestReceiverCancellation(t *testing.T) {
	for _, parent := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			p := multiPool(t, 2, 10)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var calls atomic.Int32
			for i := range 2 {
				add(t, p, Task{ID: fmt.Sprint(i), Cost: Cost{Receivers: 1, Bytes: 3}, Step: func(ctx context.Context) Result {
					return WithWorker(ctx, func(ctx context.Context) Result {
						calls.Add(1)
						<-ctx.Done()
						return Result{}
					})
				}})
			}
			done := make(chan error, 1)
			go func() { done <- p.Run(ctx) }()
			<-p.Started()
			synctest.Wait()
			if s := p.Stats(); s.Used != (Cost{Workers: 1, Receivers: 2, Bytes: 6}) {
				t.Fatal(s)
			}
			if parent {
				cancel()
			} else {
				p.Quiesce()
				synctest.Wait()
				if s := p.Stats(); s.Ready || s.Running != 1 || signalled(p.Done()) {
					t.Fatal(s)
				}
				p.Drain()
			}
			if err := <-done; err != nil || calls.Load() != 1 || p.Stats().Used != (Cost{}) || !signalled(p.Done()) {
				t.Fatal(err, p.Stats(), calls.Load())
			}
		})
	}
}
