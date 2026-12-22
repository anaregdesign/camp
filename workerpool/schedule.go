package workerpool

import (
	"container/list"
	"context"
	"time"
)

// Active indexes point at registration metadata. A burst produces no
// unbounded queue of work records. A dormant entry uses no running timer.
type entry struct {
	id              string
	step            func(context.Context) Result
	cost            Cost
	node            node
	run             *invocation
	wait            chan struct{}
	pending         bool
	next, retry, at time.Time
	index           int
}

type group struct {
	node     node
	children map[string]*group
	ready    list.List
}

type node struct {
	parent, group *group
	entry         *entry
	elem          *list.Element
}

func (n *node) activate() {
	for n.parent != nil && n.elem == nil {
		n.elem = n.parent.ready.PushBack(n)
		n = &n.parent.node
	}
}
func (n *node) remove() {
	for n.parent != nil && n.elem != nil {
		n.parent.ready.Remove(n.elem)
		n.elem = nil
		if n.parent.ready.Len() != 0 {
			break
		}
		n = &n.parent.node
	}
}

// Rotate only after admission. A blocked request holds its place and
// prevents smaller requests from continually consuming needed resources.
// Already admitted streams must still be able to finish using a worker.
func (g *group) take(free *Cost, available Cost) *entry {
	for el := g.ready.Front(); el != nil; el = el.Next() {
		n := el.Value.(*node)
		if n.group != nil {
			if e := n.group.take(free, available); e != nil {
				if n.elem != nil {
					g.ready.MoveToBack(n.elem)
				}
				return e
			}
			continue
		}
		e := n.entry
		if e.wait != nil {
			if available.Workers == 0 {
				continue
			}
		} else if !free.fits(e.cost) {
			free.protect(available, e.cost)
			continue
		}
		n.remove()
		return e
	}
	return nil
}

// Protect only the largest skipped request for each resource. The original
// snapshot is shared across all levels of this selection pass. Clearing every
// shared budget on a full stream would also stall workers needing a few bytes.
func (f *Cost) protect(available, request Cost) {
	f.Workers = min(f.Workers, max(0, available.Workers-request.Workers))
	f.Streams = min(f.Streams, max(0, available.Streams-request.Streams))
	f.Controls = min(f.Controls, max(0, available.Controls-request.Controls))
	f.Receivers = min(f.Receivers, max(0, available.Receivers-request.Receivers))
	f.Bytes = min(f.Bytes, max(0, available.Bytes-request.Bytes))
}

func (p *Pool) available() Cost {
	l := p.limits
	return Cost{Workers: l.Workers - p.used.Workers, Streams: l.Streams - p.used.Streams, Controls: l.Controls - p.used.Controls, Receivers: l.Receivers - p.used.Receivers, Bytes: l.Bytes - p.used.Bytes}
}
func (f Cost) fits(c Cost) bool {
	return c.Receivers <= f.Receivers && c.Workers <= f.Workers && c.Streams <= f.Streams && c.Controls <= f.Controls && c.Bytes <= f.Bytes
}
func (u *Cost) add(c Cost, d int) {
	u.Receivers += d * c.Receivers
	u.Workers += d * c.Workers
	u.Streams += d * c.Streams
	u.Controls += d * c.Controls
	u.Bytes += int64(d) * c.Bytes
}

type deadlines []*entry

func (d deadlines) Len() int           { return len(d) }
func (d deadlines) Less(i, j int) bool { return d[i].at.Before(d[j].at) }
func (d deadlines) Swap(i, j int)      { d[i], d[j] = d[j], d[i]; d[i].index = i; d[j].index = j }
func (d *deadlines) Push(x any)        { e := x.(*entry); e.index = len(*d); *d = append(*d, e) }
func (d *deadlines) Pop() any {
	a := *d
	i := len(a) - 1
	e := a[i]
	a[i] = nil
	*d = a[:i]
	e.index = -1
	return e
}
