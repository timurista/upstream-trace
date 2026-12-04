// Package trace loads span records from logs or trace exports, assembles
// them into traces, and answers questions about the services a request
// passed through.
package trace

import (
	"sort"
	"time"
)

// UnknownService marks the start of a path whose earlier hops are missing
// from the data, for example when a parent span was sampled out.
const UnknownService = "(unknown)"

// Span is one unit of work in one service, in a format-neutral shape.
type Span struct {
	TraceID   string
	SpanID    string
	ParentID  string
	Service   string
	Operation string
	Start     time.Time
	Duration  time.Duration
	Error     bool
}

// Trace is every span that shares a trace ID, linked parent to child.
type Trace struct {
	ID    string
	Spans []*Span

	byID     map[string]*Span
	children map[string][]*Span
	roots    []*Span
}

// Assemble groups spans by trace ID and links each span to its parent.
// A span whose parent is not in the data becomes a root. Duplicate span IDs
// within a trace keep the first record. Traces come back sorted by ID.
func Assemble(spans []*Span) []*Trace {
	byTrace := map[string]*Trace{}
	var order []string
	for _, s := range spans {
		if s == nil || s.TraceID == "" || s.SpanID == "" {
			continue
		}
		t, ok := byTrace[s.TraceID]
		if !ok {
			t = &Trace{ID: s.TraceID, byID: map[string]*Span{}, children: map[string][]*Span{}}
			byTrace[s.TraceID] = t
			order = append(order, s.TraceID)
		}
		if _, dup := t.byID[s.SpanID]; dup {
			continue
		}
		t.byID[s.SpanID] = s
		t.Spans = append(t.Spans, s)
	}

	sort.Strings(order)
	traces := make([]*Trace, 0, len(order))
	for _, id := range order {
		t := byTrace[id]
		for _, s := range t.Spans {
			if s.ParentID != "" && s.ParentID != s.SpanID {
				if _, ok := t.byID[s.ParentID]; ok {
					t.children[s.ParentID] = append(t.children[s.ParentID], s)
					continue
				}
			}
			t.roots = append(t.roots, s)
		}
		sortByStart(t.roots)
		for _, kids := range t.children {
			sortByStart(kids)
		}
		traces = append(traces, t)
	}
	return traces
}

func sortByStart(spans []*Span) {
	sort.SliceStable(spans, func(i, j int) bool {
		if !spans[i].Start.Equal(spans[j].Start) {
			return spans[i].Start.Before(spans[j].Start)
		}
		return spans[i].SpanID < spans[j].SpanID
	})
}

// Parent returns the span's parent, or nil for a root.
func (t *Trace) Parent(s *Span) *Span {
	if s.ParentID == "" || s.ParentID == s.SpanID {
		return nil
	}
	return t.byID[s.ParentID]
}

// Children returns the span's direct children, earliest first.
func (t *Trace) Children(s *Span) []*Span { return t.children[s.SpanID] }

// Roots returns spans with no parent in the data, earliest first.
func (t *Trace) Roots() []*Span { return t.roots }

// Orphaned reports whether the span names a parent that is missing.
func (t *Trace) Orphaned(s *Span) bool {
	return s.ParentID != "" && s.ParentID != s.SpanID && t.byID[s.ParentID] == nil
}

// Find returns the trace with the given ID, or nil.
func Find(traces []*Trace, id string) *Trace {
	for _, t := range traces {
		if t.ID == id {
			return t
		}
	}
	return nil
}
