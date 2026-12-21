package workerpool

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"testing/synctest"
)

func TestSurplusOracle(t *testing.T) {
	raw, err := os.ReadFile("testdata/surplus.txt")
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(rows) != 294 {
		t.Fatal(len(rows))
	}
	cost := func(n int) Cost { return Cost{Workers: n, Streams: n, Controls: n, Receivers: n, Bytes: int64(n)} }
	for _, line := range rows {
		var a, x, y, want int
		if _, err := fmt.Sscan(line, &a, &x, &y, &want); err != nil {
			t.Fatal(err)
		}
		available := cost(a)
		free := available
		free.protect(available, cost(x))
		free.protect(available, cost(y))
		if free != cost(want) {
			t.Fatalf("%s: %+v", line, free)
		}
	}
}

func TestSaturatedStreamLeavesSurplus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := DefaultLimits()
		l.Streams, l.Bytes = 1, 5
		p, err := New(l)
		if err != nil {
			t.Fatal(err)
		}
		// Leave a stream waiting for two bytes. Two bytes can still go to
		// workers, but the next byte must be protected for the waiting stream.
		for _, item := range []struct {
			id   string
			cost Cost
		}{
			{"busy", Cost{Streams: 1, Bytes: 1}},
			{"waiting", Cost{Streams: 1, Bytes: 2}},
			{"work", Cost{Workers: 1, Bytes: 2}},
			{"later", Cost{Workers: 1, Bytes: 1}},
		} {
			add(t, p, Task{ID: item.id, Path: []string{item.id}, Cost: item.cost, Step: func(ctx context.Context) Result {
				if item.id == "waiting" || item.id == "later" {
					t.Errorf("unexpected admission of %s", item.id)
				}
				<-ctx.Done()
				return Result{}
			}})
		}
		done := start(p)
		synctest.Wait()
		if got := p.Stats(); got.Used != (Cost{Workers: 1, Streams: 1, Bytes: 3}) || got.Pending != 2 {
			t.Errorf("incorrect surplus %+v", got)
		}
		p.Drain()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}
