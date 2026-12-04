package trace

import (
	"bytes"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func loadFile(t *testing.T, path string, f Format) []*Span {
	t.Helper()
	fh, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	spans, err := Load(fh, f)
	if err != nil {
		t.Fatalf("load %s: %v", path, err)
	}
	return spans
}

// All three fixtures describe the same trace: frontend -> api -> db, with
// the error starting in db.
func TestLoadFormatsAgree(t *testing.T) {
	want := []Span{
		{TraceID: "abc123", SpanID: "1", Service: "frontend", Duration: 50 * time.Millisecond, Error: true},
		{TraceID: "abc123", SpanID: "2", ParentID: "1", Service: "api", Duration: 40 * time.Millisecond, Error: true},
		{TraceID: "abc123", SpanID: "3", ParentID: "2", Service: "db", Duration: 30 * time.Millisecond, Error: true},
	}
	start := time.UnixMicro(1700000000000000).UTC()
	for _, tc := range []struct {
		file string
		want Format
	}{
		{"testdata/spans.ndjson", FormatNDJSON},
		{"testdata/jaeger.json", FormatJaeger},
		{"testdata/zipkin.json", FormatZipkin},
	} {
		t.Run(string(tc.want), func(t *testing.T) {
			data, err := os.ReadFile(tc.file)
			if err != nil {
				t.Fatal(err)
			}
			if got := Detect(data); got != tc.want {
				t.Fatalf("Detect = %s, want %s", got, tc.want)
			}
			spans := loadFile(t, tc.file, FormatAuto)
			if len(spans) != len(want) {
				t.Fatalf("got %d spans, want %d", len(spans), len(want))
			}
			for i, s := range spans {
				w := want[i]
				if s.TraceID != w.TraceID || s.SpanID != w.SpanID || s.ParentID != w.ParentID ||
					s.Service != w.Service || s.Duration != w.Duration || s.Error != w.Error {
					t.Errorf("span %d = %+v, want %+v", i, *s, w)
				}
				wantStart := start.Add(time.Duration(i) * time.Millisecond)
				if !s.Start.Equal(wantStart) {
					t.Errorf("span %d start = %v, want %v", i, s.Start, wantStart)
				}
			}
		})
	}
}

func TestLoadNDJSONErrors(t *testing.T) {
	for _, in := range []string{
		`{"span_id": "1", "service": "a"}`,
		`{"trace_id": "t", "span_id": "1", "start": "yesterday"}`,
		`not json`,
	} {
		if _, err := Load(strings.NewReader(in), FormatNDJSON); err == nil {
			t.Errorf("Load(%q) succeeded, want error", in)
		}
	}
}

func TestParseFormat(t *testing.T) {
	if f, err := ParseFormat(" Jaeger "); err != nil || f != FormatJaeger {
		t.Errorf("ParseFormat = %q, %v", f, err)
	}
	if _, err := ParseFormat("otlp"); err == nil {
		t.Error("ParseFormat(otlp) succeeded, want error")
	}
}

// fixture builds traces from compact records: trace, span, parent, service,
// duration in ms, error.
type rec struct {
	trace, span, parent, service string
	ms                           int
	err                          bool
}

func build(recs ...rec) []*Trace {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var spans []*Span
	for i, r := range recs {
		spans = append(spans, &Span{
			TraceID: r.trace, SpanID: r.span, ParentID: r.parent, Service: r.service,
			Operation: "op-" + r.span,
			Start:     base.Add(time.Duration(i) * time.Millisecond),
			Duration:  time.Duration(r.ms) * time.Millisecond, Error: r.err,
		})
	}
	return Assemble(spans)
}

func sample() []*Trace {
	return build(
		// t1: web -> gw -> orders -> (orders nested) -> db
		rec{"t1", "a", "", "web", 100, false},
		rec{"t1", "b", "a", "gw", 90, false},
		rec{"t1", "c", "b", "orders", 80, false},
		rec{"t1", "d", "c", "orders", 20, false},
		rec{"t1", "e", "d", "db", 10, false},
		// t2: web -> gw -> orders, db fails, then payments fails via fraud
		rec{"t2", "a", "", "web", 300, true},
		rec{"t2", "b", "a", "gw", 290, true},
		rec{"t2", "c", "b", "orders", 280, true},
		rec{"t2", "d", "c", "payments", 200, true},
		rec{"t2", "e", "d", "fraud", 150, true},
		// t3: cron -> orders, error inside orders itself
		rec{"t3", "a", "", "cron", 60, true},
		rec{"t3", "b", "a", "orders", 50, true},
		rec{"t3", "c", "b", "db", 5, false},
		// t4: orders span whose parent is missing
		rec{"t4", "x", "gone", "orders", 40, false},
	)
}

func TestAssemble(t *testing.T) {
	traces := build(
		rec{"t2", "a", "", "svc", 1, false},
		rec{"t1", "a", "", "svc", 1, false},
		rec{"t1", "a", "", "dup", 1, false}, // duplicate span ID: dropped
		rec{"t1", "b", "a", "svc", 1, false},
		rec{"t1", "c", "missing", "svc", 1, false},
		rec{"t1", "d", "d", "svc", 1, false}, // self-parent: treated as root
	)
	if len(traces) != 2 || traces[0].ID != "t1" || traces[1].ID != "t2" {
		t.Fatalf("traces not grouped and sorted: %v", traces)
	}
	t1 := traces[0]
	if len(t1.Spans) != 4 {
		t.Fatalf("t1 has %d spans, want 4", len(t1.Spans))
	}
	if got := len(t1.Roots()); got != 3 {
		t.Errorf("t1 has %d roots, want 3 (a, orphan c, self-parent d)", got)
	}
	if kids := t1.Children(t1.byID["a"]); len(kids) != 1 || kids[0].SpanID != "b" {
		t.Errorf("children of a = %v", kids)
	}
	if !t1.Orphaned(t1.byID["c"]) || t1.Orphaned(t1.byID["d"]) {
		t.Error("orphan detection wrong")
	}
	if Find(traces, "t2") == nil || Find(traces, "nope") != nil {
		t.Error("Find wrong")
	}
}

func TestUpstreamPath(t *testing.T) {
	traces := sample()
	cases := map[string][]string{
		"t1": {"web", "gw", "orders", "db"},
		"t3": {"cron", "orders", "db"},
	}
	for id, want := range cases {
		tr := Find(traces, id)
		db := tr.EntrySpans("db")
		if len(db) != 1 {
			t.Fatalf("%s: %d db entry spans", id, len(db))
		}
		if got := tr.UpstreamPath(db[0]); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: path = %v, want %v", id, got, want)
		}
	}
	t4 := Find(traces, "t4")
	if got := t4.UpstreamPath(t4.EntrySpans("orders")[0]); !reflect.DeepEqual(got, []string{UnknownService, "orders"}) {
		t.Errorf("orphan path = %v", got)
	}
}

func TestEntrySpansSkipNested(t *testing.T) {
	t1 := Find(sample(), "t1")
	if got := t1.EntrySpans("orders"); len(got) != 1 || got[0].SpanID != "c" {
		t.Errorf("entry spans = %v, want only c", got)
	}
}

func TestPaths(t *testing.T) {
	paths := Paths(sample(), "orders")
	if len(paths) != 3 {
		t.Fatalf("got %d paths, want 3", len(paths))
	}
	top := paths[0]
	if !reflect.DeepEqual(top.Path, []string{"web", "gw", "orders"}) || top.Count != 2 || top.Errors != 1 {
		t.Errorf("top path = %v count %d errors %d", top.Path, top.Count, top.Errors)
	}
	if top.Percentile(50) != 80*time.Millisecond || top.Percentile(95) != 280*time.Millisecond {
		t.Errorf("percentiles = %v, %v", top.Percentile(50), top.Percentile(95))
	}
	if top.ExampleTrace != "t1" {
		t.Errorf("example trace = %s", top.ExampleTrace)
	}
	if !reflect.DeepEqual(paths[1].Path, []string{UnknownService, "orders"}) {
		t.Errorf("second path = %v (ties sort by path text)", paths[1].Path)
	}
}

func TestCallers(t *testing.T) {
	root := Callers(sample(), "orders", 0)
	if root.Count != 4 || root.Errors != 2 {
		t.Fatalf("root count %d errors %d", root.Count, root.Errors)
	}
	gw := root.index["gw"]
	if gw == nil || gw.Count != 2 || gw.index["web"] == nil || gw.index["web"].Count != 2 {
		t.Fatalf("gw branch wrong: %+v", gw)
	}
	if root.Children[0].Service != "gw" {
		t.Errorf("busiest caller should sort first, got %s", root.Children[0].Service)
	}
	shallow := Callers(sample(), "orders", 1)
	if len(shallow.index["gw"].Children) != 0 {
		t.Error("depth 1 should stop at direct callers")
	}
}

func TestDeps(t *testing.T) {
	root := Deps(sample(), "orders", 0)
	db := root.index["db"]
	if db == nil || db.Count != 2 {
		t.Fatalf("db = %+v, want 2 calls (nested orders span counts as orders)", db)
	}
	pay := root.index["payments"]
	if pay == nil || pay.Errors != 1 || pay.index["fraud"] == nil {
		t.Fatalf("payments branch wrong: %+v", pay)
	}
	if len(Deps(sample(), "orders", 1).index["payments"].Children) != 0 {
		t.Error("depth 1 should stop at direct dependencies")
	}
}

func TestBlame(t *testing.T) {
	failed, stats := Blame(sample(), "orders")
	if failed != 2 {
		t.Fatalf("failed = %d, want 2", failed)
	}
	got := map[string]int{}
	for _, b := range stats {
		got[b.Service] = b.Count
	}
	if !reflect.DeepEqual(got, map[string]int{"fraud": 1, "orders": 1}) {
		t.Errorf("origins = %v, want fraud and orders itself", got)
	}
}

func TestServices(t *testing.T) {
	stats := Services(sample())
	by := map[string]*ServiceStat{}
	for _, s := range stats {
		by[s.Service] = s
	}
	o := by["orders"]
	if o.Spans != 5 || o.Entries != 4 || o.Errors != 2 || o.Traces != 4 {
		t.Errorf("orders = %+v", *o)
	}
	if stats[0].Service != "orders" {
		t.Errorf("busiest service should sort first, got %s", stats[0].Service)
	}
}

func TestPercentile(t *testing.T) {
	var st Stats
	if st.Percentile(50) != 0 {
		t.Error("empty percentile should be 0")
	}
	for i := 1; i <= 10; i++ {
		st.add(&Span{Duration: time.Duration(i) * time.Millisecond})
	}
	for p, want := range map[float64]time.Duration{0: 1, 50: 5, 95: 10, 100: 10} {
		if got := st.Percentile(p); got != want*time.Millisecond {
			t.Errorf("p%v = %v, want %v", p, got, want*time.Millisecond)
		}
	}
}

func TestRenderers(t *testing.T) {
	traces := sample()
	var buf bytes.Buffer

	if err := WriteTree(&buf, "callers", Callers(traces, "orders", 0)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"orders  4 req, 2 err (50%)", "├── gw  2 req", "│   └── web  2 req", "(unknown)  1 req"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("tree output missing %q:\n%s", want, buf.String())
		}
	}

	buf.Reset()
	if err := WriteDOT(&buf, Callers(traces, "orders", 0), true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"gw" -> "orders" [label="2"]`) || !strings.Contains(buf.String(), `"web" -> "gw" [label="2"]`) {
		t.Errorf("dot output wrong:\n%s", buf.String())
	}

	buf.Reset()
	if err := WriteTraceTree(&buf, Find(traces, "t2")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "└── fraud op-e") || !strings.Contains(buf.String(), "ERROR") {
		t.Errorf("trace tree wrong:\n%s", buf.String())
	}

	buf.Reset()
	if err := WriteJSON(&buf, Paths(traces, "orders")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"p95_ms": 280`) {
		t.Errorf("json output wrong:\n%s", buf.String())
	}
}

func TestFormatDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0:                         "0",
		1500 * time.Nanosecond:    "2µs",
		1234567 * time.Nanosecond: "1.2ms",
		1500 * time.Millisecond:   "1.5s",
	} {
		if got := FormatDuration(d); got != want {
			t.Errorf("FormatDuration(%v) = %q, want %q", d, got, want)
		}
	}
}
