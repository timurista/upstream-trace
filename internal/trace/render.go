package trace

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

// FormatDuration prints a duration at a readable precision.
func FormatDuration(d time.Duration) string {
	switch {
	case d == 0:
		return "0"
	case d < time.Millisecond:
		return d.Round(time.Microsecond).String()
	case d < time.Second:
		return d.Round(100 * time.Microsecond).String()
	default:
		return d.Round(time.Millisecond).String()
	}
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// WriteServices prints the service list.
func WriteServices(w io.Writer, stats []*ServiceStat) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SERVICE\tTRACES\tREQUESTS\tERRORS\tSPANS")
	for _, s := range stats {
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\n", s.Service, s.Traces, s.Entries, s.Errors, s.Spans)
	}
	return tw.Flush()
}

// WritePaths prints upstream paths as a table.
func WritePaths(w io.Writer, service string, paths []*PathStat, top int) error {
	total := 0
	for _, p := range paths {
		total += p.Count
	}
	if total == 0 {
		_, err := fmt.Fprintf(w, "No requests into %s found.\n", service)
		return err
	}
	fmt.Fprintf(w, "Upstream paths into %s (%d requests, %d distinct paths)\n\n", service, total, len(paths))
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "COUNT\tSHARE\tERR\tP50\tP95\tPATH")
	for i, p := range paths {
		if top > 0 && i >= top {
			break
		}
		fmt.Fprintf(tw, "%d\t%.0f%%\t%d\t%s\t%s\t%s\n",
			p.Count, 100*float64(p.Count)/float64(total), p.Errors,
			FormatDuration(p.Percentile(50)), FormatDuration(p.Percentile(95)),
			strings.Join(p.Path, " → "))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if top > 0 && len(paths) > top {
		fmt.Fprintf(w, "\n%d more paths not shown (use --top 0 for all)\n", len(paths)-top)
	}
	return nil
}

// WriteTree prints a caller or dependency tree.
func WriteTree(w io.Writer, title string, root *Node) error {
	if root.Count == 0 {
		_, err := fmt.Fprintf(w, "No requests into %s found.\n", root.Service)
		return err
	}
	fmt.Fprintf(w, "%s\n\n", title)
	fmt.Fprintf(w, "%s  %s\n", root.Service, nodeSummary(root))
	writeChildren(w, root, "")
	return nil
}

func writeChildren(w io.Writer, n *Node, prefix string) {
	for i, c := range n.Children {
		last := i == len(n.Children)-1
		branch, next := "├── ", "│   "
		if last {
			branch, next = "└── ", "    "
		}
		fmt.Fprintf(w, "%s%s%s  %s\n", prefix, branch, c.Service, nodeSummary(c))
		writeChildren(w, c, prefix+next)
	}
}

func nodeSummary(n *Node) string {
	s := fmt.Sprintf("%d req", n.Count)
	if n.Errors > 0 {
		s += fmt.Sprintf(", %d err (%.0f%%)", n.Errors, 100*float64(n.Errors)/float64(n.Count))
	}
	return s + fmt.Sprintf(", p50 %s, p95 %s", FormatDuration(n.Percentile(50)), FormatDuration(n.Percentile(95)))
}

// WriteDOT prints a tree as a Graphviz digraph. Edges point in the
// direction of the call. For a caller tree, set upstream to true.
func WriteDOT(w io.Writer, root *Node, upstream bool) error {
	type edge struct{ from, to string }
	counts := map[edge]int{}
	var walk func(n *Node)
	walk = func(n *Node) {
		for _, c := range n.Children {
			e := edge{n.Service, c.Service}
			if upstream {
				e = edge{c.Service, n.Service}
			}
			counts[e] += c.Count
			walk(c)
		}
	}
	walk(root)
	edges := make([]edge, 0, len(counts))
	for e := range counts {
		edges = append(edges, e)
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].from != edges[j].from {
			return edges[i].from < edges[j].from
		}
		return edges[i].to < edges[j].to
	})
	fmt.Fprintln(w, "digraph upstream {")
	fmt.Fprintln(w, "  rankdir=LR;")
	fmt.Fprintf(w, "  %q [style=bold];\n", root.Service)
	for _, e := range edges {
		fmt.Fprintf(w, "  %q -> %q [label=\"%d\"];\n", e.from, e.to, counts[e])
	}
	_, err := fmt.Fprintln(w, "}")
	return err
}

// WriteBlame prints where failed requests into a service started failing.
func WriteBlame(w io.Writer, service string, failed int, stats []*BlameStat) error {
	if failed == 0 {
		_, err := fmt.Fprintf(w, "No failed requests into %s found.\n", service)
		return err
	}
	fmt.Fprintf(w, "Where failed requests into %s started failing (%d failed requests)\n\n", service, failed)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "COUNT\tSHARE\tORIGIN\tEXAMPLE TRACE")
	for _, b := range stats {
		origin := b.Service
		if b.Operation != "" {
			origin += " " + b.Operation
		}
		if b.Service == service {
			origin += "  (inside " + service + ")"
		}
		fmt.Fprintf(tw, "%d\t%.0f%%\t%s\t%s\n", b.Count, 100*float64(b.Count)/float64(failed), origin, b.ExampleTrace)
	}
	return tw.Flush()
}

// WriteTraceTree prints one trace as an indented span tree.
func WriteTraceTree(w io.Writer, t *Trace) error {
	var start time.Time
	for _, s := range t.Spans {
		if !s.Start.IsZero() && (start.IsZero() || s.Start.Before(start)) {
			start = s.Start
		}
	}
	fmt.Fprintf(w, "Trace %s (%d spans)\n\n", t.ID, len(t.Spans))
	seen := map[string]bool{}
	var walk func(s *Span, prefix string, last bool, top bool)
	walk = func(s *Span, prefix string, last bool, top bool) {
		if seen[s.SpanID] {
			return
		}
		seen[s.SpanID] = true
		branch, next := "├── ", "│   "
		if last {
			branch, next = "└── ", "    "
		}
		if top {
			branch, next = "", ""
		}
		label := s.Service
		if s.Operation != "" {
			label += " " + s.Operation
		}
		offset := ""
		if !start.IsZero() && !s.Start.IsZero() {
			offset = "+" + FormatDuration(s.Start.Sub(start)) + " "
		}
		mark := ""
		if s.Error {
			mark = "  ERROR"
		}
		if t.Orphaned(s) {
			mark += "  (parent missing)"
		}
		fmt.Fprintf(w, "%s%s%s  %s%s%s\n", prefix, branch, label, offset, FormatDuration(s.Duration), mark)
		kids := t.Children(s)
		for i, c := range kids {
			walk(c, prefix+next, i == len(kids)-1, false)
		}
	}
	for _, r := range t.Roots() {
		walk(r, "", true, true)
	}
	return nil
}

// JSON shapes. Durations are in milliseconds.

type jsonStats struct {
	Count  int     `json:"count"`
	Errors int     `json:"errors"`
	P50MS  float64 `json:"p50_ms"`
	P95MS  float64 `json:"p95_ms"`
}

func toJSONStats(s *Stats) jsonStats {
	return jsonStats{Count: s.Count, Errors: s.Errors, P50MS: ms(s.Percentile(50)), P95MS: ms(s.Percentile(95))}
}

type jsonNode struct {
	Service string `json:"service"`
	jsonStats
	Children []*jsonNode `json:"children,omitempty"`
}

func toJSONNode(n *Node) *jsonNode {
	j := &jsonNode{Service: n.Service, jsonStats: toJSONStats(&n.Stats)}
	for _, c := range n.Children {
		j.Children = append(j.Children, toJSONNode(c))
	}
	return j
}

// WriteJSON prints a result as indented JSON.
func WriteJSON(w io.Writer, v any) error {
	switch x := v.(type) {
	case *Node:
		v = toJSONNode(x)
	case []*PathStat:
		type jp struct {
			Path []string `json:"path"`
			jsonStats
			ExampleTrace string `json:"example_trace"`
		}
		out := make([]jp, 0, len(x))
		for _, p := range x {
			out = append(out, jp{Path: p.Path, jsonStats: toJSONStats(&p.Stats), ExampleTrace: p.ExampleTrace})
		}
		v = out
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
