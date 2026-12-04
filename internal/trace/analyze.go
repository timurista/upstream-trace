package trace

import (
	"sort"
	"strings"
	"time"
)

// In this tool, "upstream" follows the request: a service's upstream is
// whatever called it, back to the request's entry point, and its downstream
// is whatever it calls. (Envoy and some proxies use the opposite words.)

// EntrySpans returns the spans where a request enters the service: spans of
// that service whose parent is missing or belongs to another service.
// Nested spans inside the same service are skipped so each hop counts once.
func (t *Trace) EntrySpans(service string) []*Span {
	var out []*Span
	for _, s := range t.Spans {
		if s.Service != service {
			continue
		}
		if p := t.Parent(s); p == nil || p.Service != service {
			out = append(out, s)
		}
	}
	sortByStart(out)
	return out
}

// UpstreamPath returns the services a request passed through to reach s,
// from the entry point to s's own service, with repeated hops inside one
// service collapsed. If the chain is cut short by a missing parent, the path
// starts with UnknownService.
func (t *Trace) UpstreamPath(s *Span) []string {
	var rev []string
	seen := map[string]bool{}
	cur := s
	for cur != nil && !seen[cur.SpanID] {
		seen[cur.SpanID] = true
		if len(rev) == 0 || rev[len(rev)-1] != cur.Service {
			rev = append(rev, cur.Service)
		}
		if t.Orphaned(cur) {
			rev = append(rev, UnknownService)
			break
		}
		cur = t.Parent(cur)
	}
	path := make([]string, len(rev))
	for i, svc := range rev {
		path[len(rev)-1-i] = svc
	}
	return path
}

// Stats summarizes a set of requests.
type Stats struct {
	Count  int
	Errors int
	durs   []time.Duration
}

func (st *Stats) add(s *Span) {
	st.Count++
	if s.Error {
		st.Errors++
	}
	st.durs = append(st.durs, s.Duration)
}

// Percentile returns the nearest-rank percentile (0-100) of durations.
func (st *Stats) Percentile(p float64) time.Duration {
	if len(st.durs) == 0 {
		return 0
	}
	d := append([]time.Duration(nil), st.durs...)
	sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
	rank := int(p/100*float64(len(d)) + 0.999999)
	if rank < 1 {
		rank = 1
	}
	if rank > len(d) {
		rank = len(d)
	}
	return d[rank-1]
}

// PathStat counts the requests that reached a service by one upstream path.
type PathStat struct {
	Path []string
	Stats
	ExampleTrace string
}

// Paths lists every distinct upstream path into service, most common first.
// Latency and errors are those of the service's entry span.
func Paths(traces []*Trace, service string) []*PathStat {
	byKey := map[string]*PathStat{}
	for _, t := range traces {
		for _, s := range t.EntrySpans(service) {
			path := t.UpstreamPath(s)
			key := strings.Join(path, "\x00")
			ps, ok := byKey[key]
			if !ok {
				ps = &PathStat{Path: path, ExampleTrace: t.ID}
				byKey[key] = ps
			}
			ps.add(s)
		}
	}
	out := make([]*PathStat, 0, len(byKey))
	for _, ps := range byKey {
		out = append(out, ps)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return strings.Join(out[i].Path, ">") < strings.Join(out[j].Path, ">")
	})
	return out
}

// Node is one service in a caller or dependency tree.
type Node struct {
	Service string
	Stats
	Children []*Node

	index map[string]*Node
}

func newNode(service string) *Node { return &Node{Service: service, index: map[string]*Node{}} }

func (n *Node) child(service string) *Node {
	c, ok := n.index[service]
	if !ok {
		c = newNode(service)
		n.index[service] = c
		n.Children = append(n.Children, c)
	}
	return c
}

func (n *Node) sortTree() {
	sort.Slice(n.Children, func(i, j int) bool {
		if n.Children[i].Count != n.Children[j].Count {
			return n.Children[i].Count > n.Children[j].Count
		}
		return n.Children[i].Service < n.Children[j].Service
	})
	for _, c := range n.Children {
		c.sortTree()
	}
}

// Callers builds the upstream tree for service: its direct callers, their
// callers, and so on, up to depth levels (0 means no limit). Every node
// counts requests that entered service through that chain, with the
// errors and latency of service's entry span.
func Callers(traces []*Trace, service string, depth int) *Node {
	root := newNode(service)
	for _, t := range traces {
		for _, s := range t.EntrySpans(service) {
			root.add(s)
			path := t.UpstreamPath(s)
			n := root
			level := 0
			for i := len(path) - 2; i >= 0; i-- {
				if depth > 0 && level >= depth {
					break
				}
				n = n.child(path[i])
				n.add(s)
				level++
			}
		}
	}
	root.sortTree()
	return root
}

// Deps builds the downstream tree for service: what it calls, what those
// call, and so on, up to depth levels (0 means no limit). Each node holds
// the calls into that service from its parent in the tree, with their own
// errors and latency.
func Deps(traces []*Trace, service string, depth int) *Node {
	root := newNode(service)
	for _, t := range traces {
		for _, s := range t.EntrySpans(service) {
			root.add(s)
			walkDeps(t, s, root, 0, depth, map[string]bool{})
		}
	}
	root.sortTree()
	return root
}

func walkDeps(t *Trace, s *Span, n *Node, level, depth int, seen map[string]bool) {
	if seen[s.SpanID] {
		return
	}
	seen[s.SpanID] = true
	for _, c := range t.Children(s) {
		if c.Service == s.Service {
			walkDeps(t, c, n, level, depth, seen)
			continue
		}
		if depth > 0 && level >= depth {
			continue
		}
		cn := n.child(c.Service)
		cn.add(c)
		walkDeps(t, c, cn, level+1, depth, seen)
	}
}

// BlameStat counts failed requests whose error started at one operation.
type BlameStat struct {
	Service      string `json:"service"`
	Operation    string `json:"operation"`
	Count        int    `json:"count"`
	ExampleTrace string `json:"example_trace"`
}

// Blame follows each failed request into service down to where the error
// began: the deepest failed span with no failed children, taking the
// earliest failed child at each step. It returns the number of failed
// requests and the origins, most common first.
func Blame(traces []*Trace, service string) (int, []*BlameStat) {
	failed := 0
	byKey := map[string]*BlameStat{}
	for _, t := range traces {
		for _, s := range t.EntrySpans(service) {
			if !s.Error {
				continue
			}
			failed++
			o := errorOrigin(t, s, map[string]bool{})
			key := o.Service + "\x00" + o.Operation
			bs, ok := byKey[key]
			if !ok {
				bs = &BlameStat{Service: o.Service, Operation: o.Operation, ExampleTrace: t.ID}
				byKey[key] = bs
			}
			bs.Count++
		}
	}
	out := make([]*BlameStat, 0, len(byKey))
	for _, bs := range byKey {
		out = append(out, bs)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		if out[i].Service != out[j].Service {
			return out[i].Service < out[j].Service
		}
		return out[i].Operation < out[j].Operation
	})
	return failed, out
}

func errorOrigin(t *Trace, s *Span, seen map[string]bool) *Span {
	seen[s.SpanID] = true
	for _, c := range t.Children(s) {
		if c.Error && !seen[c.SpanID] {
			return errorOrigin(t, c, seen)
		}
	}
	return s
}

// ServiceStat summarizes one service across all traces.
type ServiceStat struct {
	Service string `json:"service"`
	Spans   int    `json:"spans"`
	Entries int    `json:"requests"`
	Errors  int    `json:"errors"`
	Traces  int    `json:"traces"`
}

// Services lists every service in the data, busiest first. Entries and
// Errors count entry spans, so nested work inside a service counts once.
func Services(traces []*Trace) []*ServiceStat {
	by := map[string]*ServiceStat{}
	for _, t := range traces {
		inTrace := map[string]bool{}
		for _, s := range t.Spans {
			st, ok := by[s.Service]
			if !ok {
				st = &ServiceStat{Service: s.Service}
				by[s.Service] = st
			}
			st.Spans++
			if !inTrace[s.Service] {
				inTrace[s.Service] = true
				st.Traces++
			}
			if p := t.Parent(s); p == nil || p.Service != s.Service {
				st.Entries++
				if s.Error {
					st.Errors++
				}
			}
		}
	}
	out := make([]*ServiceStat, 0, len(by))
	for _, st := range by {
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Entries != out[j].Entries {
			return out[i].Entries > out[j].Entries
		}
		return out[i].Service < out[j].Service
	})
	return out
}
