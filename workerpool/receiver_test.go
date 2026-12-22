package workerpool

import (
	"context"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
	"testing/synctest"
)

func TestReceiverOracle(t *testing.T) {
	raw, err := os.ReadFile("testdata/receiver.txt")
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(rows) != 125 {
		t.Fatal(len(rows))
	}
	for _, line := range rows {
		var b, r, x int64
		var want bool
		if _, err := fmt.Sscan(line, &b, &r, &x, &want); err != nil {
			t.Fatal(err)
		}
		for _, reverse := range []bool{false, true} {
			l := DefaultLimits()
			l.Bytes = b
			p, err := New(l)
			if err != nil {
				t.Fatal(err)
			}
			a, c := Cost{Receivers: 1, Bytes: r}, Cost{Workers: 1, Bytes: x}
			if reverse {
				a, c = c, a
			}
			f := func(context.Context) Result { return Result{} }
			ok := p.Register(Task{ID: "a", Step: f, Cost: a}) == nil && p.Register(Task{ID: "b", Step: f, Cost: c}) == nil
			if ok != want {
				t.Fatal(line, reverse, ok)
			}
		}
	}
}

func TestReceiverRegistration(t *testing.T) {
	l := DefaultLimits()
	l.Bytes = math.MaxInt64
	p, err := New(l)
	if err != nil {
		t.Fatal(err)
	}
	f := func(context.Context) Result { return Result{} }
	add(t, p, Task{ID: "full", Cost: Cost{Bytes: l.Bytes - 1}, Step: f})
	for _, c := range []Cost{{Receivers: -1}, {Receivers: 2, Bytes: 1}, {Receivers: 1}, {Receivers: 1, Bytes: 2}, {Receivers: 1, Workers: 1, Bytes: 1}, {Receivers: 1, Streams: 1, Bytes: 1}, {Receivers: 1, Controls: 1, Bytes: 1}} {
		if p.Register(Task{ID: "source", Step: f, Cost: c}) == nil {
			t.Fatal(c)
		}
	}
	add(t, p, Task{ID: "source", Step: f, Cost: Cost{Receivers: 1, Bytes: 1}})
	if p.Register(Task{ID: "duplicate", Step: f, Cost: Cost{Receivers: 1, Bytes: 1}}) == nil {
		t.Fatal("receiver beyond byte budget")
	}
}

func TestReceiverUnderSaturation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := small(t)
		hold := make(chan struct{})
		add(t, p, Task{ID: "worker", Step: func(context.Context) Result { <-hold; return Result{} }})
		add(t, p, Task{ID: "ordinary", Cost: Cost{Streams: 1, Controls: 1, Bytes: 512}, Step: func(context.Context) Result { <-p.Quiescing(); return Result{} }})
		add(t, p, Task{ID: "set", Cost: Cost{Receivers: 1, Bytes: 512}, Step: func(ctx context.Context) Result {
			r := WithWorker(ctx, func(context.Context) Result {
				if p.Stats().Used.Workers != 1 {
					t.Error("worker missing")
				}
				return Result{}
			})
			<-p.Quiescing()
			return r
		}})
		end := start(p)
		synctest.Wait()
		if got := p.Stats(); got.Running != 3 || got.Used != (Cost{Workers: 1, Streams: 1, Receivers: 1, Controls: 1, Bytes: 1024}) {
			t.Fatal(got)
		}
		close(hold)
		synctest.Wait()
		if got := p.Stats(); got.Running != 2 || got.Used.Workers != 0 || got.Used.Receivers != 1 {
			t.Fatal(got)
		}
		p.Quiesce()
		if err := <-end; err != nil || p.Stats().Used != (Cost{}) {
			t.Fatal(err, p.Stats())
		}
	})
}
