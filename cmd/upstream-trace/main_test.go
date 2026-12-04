package main

import (
	"bytes"
	"strings"
	"testing"
)

const demo = "../../examples/checkout-spans.ndjson"

func runCLI(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

func TestCommandsOnDemoData(t *testing.T) {
	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"services", demo}, []string{"checkout", "nightly-reconciler"}},
		{[]string{"paths", "--service", "checkout", demo}, []string{"web → api-gateway → checkout", "(unknown) → checkout"}},
		{[]string{"callers", "--service", "checkout", demo}, []string{"├── api-gateway", "web", "mobile-api"}},
		{[]string{"deps", "--service", "checkout", "--depth", "1", demo}, []string{"payments", "inventory"}},
		{[]string{"blame", "--service", "checkout", demo}, []string{"inventory Reserve", "fraud-check Score"}},
		{[]string{"tree", "--trace", "t0003", demo}, []string{"Trace t0003", "└── fraud-check Score"}},
		{[]string{"callers", "--service", "checkout", "--dot", demo}, []string{`"api-gateway" -> "checkout"`}},
		{[]string{"paths", "--service", "checkout", "--json", demo}, []string{`"path": [`, `"example_trace"`}},
		{[]string{"version"}, []string{"upstream-trace"}},
	}
	for _, tc := range cases {
		code, out, errs := runCLI(t, "", tc.args...)
		if code != 0 {
			t.Errorf("%v: exit %d, stderr %s", tc.args, code, errs)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(out, w) {
				t.Errorf("%v: output missing %q:\n%s", tc.args, w, out)
			}
		}
	}
}

func TestDepthLimitsDeps(t *testing.T) {
	_, out, _ := runCLI(t, "", "deps", "--service", "checkout", "--depth", "1", demo)
	if strings.Contains(out, "fraud-check") {
		t.Errorf("depth 1 should hide fraud-check:\n%s", out)
	}
}

func TestStdin(t *testing.T) {
	in := `{"trace_id":"t","span_id":"1","service":"a"}
{"trace_id":"t","span_id":"2","parent_id":"1","service":"b"}`
	code, out, errs := runCLI(t, in, "paths", "--service", "b")
	if code != 0 || !strings.Contains(out, "a → b") {
		t.Errorf("exit %d, out %q, err %q", code, out, errs)
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"bogus"},
		{"paths", demo},
		{"tree", demo},
		{"services", "--dot", demo},
		{"services", "--format", "xml", demo},
	} {
		if code, _, _ := runCLI(t, "", args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
	if code, _, _ := runCLI(t, "", "tree", "--trace", "nope", demo); code != 1 {
		t.Errorf("missing trace: exit %d, want 1", code)
	}
	if code, _, _ := runCLI(t, "", "services", "no-such-file.json"); code != 1 {
		t.Errorf("missing file: exit %d, want 1", code)
	}
}
