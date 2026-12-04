// Command upstream-trace answers "how did requests reach this service, and
// where did they break?" from span logs or trace exports.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/timurista/upstream-trace/internal/trace"
)

var version = "dev"

const usage = `upstream-trace: trace a service's upstream callers from span logs.

Usage:
  upstream-trace <command> [flags] [file ...]

Reads span records from the files, or from stdin when no file is given or
the file is "-". Input can be newline-delimited JSON, a Jaeger JSON export,
or a Zipkin v2 JSON array; the format is detected unless --format is set.

Commands:
  services                 List services with request and error counts.
  paths   --service NAME   Rank the distinct upstream paths into a service.
  callers --service NAME   Show the upstream caller tree of a service.
  deps    --service NAME   Show the downstream dependency tree of a service.
  blame   --service NAME   Find where failed requests into a service started failing.
  tree    --trace ID       Print one trace as a span tree.
  version                  Print the version.

Run "upstream-trace <command> -h" for a command's flags.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(stdout, usage)
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	cmd, rest := args[0], args[1:]
	if cmd == "version" {
		fmt.Fprintln(stdout, "upstream-trace", version)
		return 0
	}

	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	service := fs.String("service", "", "service to trace")
	traceID := fs.String("trace", "", "trace ID (tree command)")
	depth := fs.Int("depth", 0, "levels to show in callers/deps trees (0 = all)")
	top := fs.Int("top", 20, "rows to show in paths (0 = all)")
	format := fs.String("format", "auto", "input format: auto, ndjson, jaeger or zipkin")
	asJSON := fs.Bool("json", false, "print JSON instead of text")
	asDOT := fs.Bool("dot", false, "print a Graphviz graph (callers and deps)")
	if err := fs.Parse(rest); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	switch cmd {
	case "services", "paths", "callers", "deps", "blame", "tree":
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n%s", cmd, usage)
		return 2
	}
	needsService := cmd == "paths" || cmd == "callers" || cmd == "deps" || cmd == "blame"
	if needsService && *service == "" {
		fmt.Fprintf(stderr, "%s: --service is required\n", cmd)
		return 2
	}
	if cmd == "tree" && *traceID == "" {
		fmt.Fprintln(stderr, "tree: --trace is required")
		return 2
	}
	if *asDOT && cmd != "callers" && cmd != "deps" {
		fmt.Fprintf(stderr, "%s: --dot works with callers and deps only\n", cmd)
		return 2
	}

	f, err := trace.ParseFormat(*format)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	spans, err := loadAll(fs.Args(), stdin, f)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	traces := trace.Assemble(spans)

	if err := dispatch(cmd, traces, *service, *traceID, *depth, *top, *asJSON, *asDOT, stdout); err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	return 0
}

func dispatch(cmd string, traces []*trace.Trace, service, traceID string, depth, top int, asJSON, asDOT bool, w io.Writer) error {
	switch cmd {
	case "services":
		stats := trace.Services(traces)
		if asJSON {
			return trace.WriteJSON(w, stats)
		}
		return trace.WriteServices(w, stats)
	case "paths":
		paths := trace.Paths(traces, service)
		if asJSON {
			return trace.WriteJSON(w, paths)
		}
		return trace.WritePaths(w, service, paths, top)
	case "callers", "deps":
		var root *trace.Node
		var title string
		if cmd == "callers" {
			root = trace.Callers(traces, service, depth)
			title = "Upstream callers of " + service + " (each level is who called the level above)"
		} else {
			root = trace.Deps(traces, service, depth)
			title = "Downstream dependencies of " + service + " (each level is what the level above called)"
		}
		switch {
		case asDOT:
			return trace.WriteDOT(w, root, cmd == "callers")
		case asJSON:
			return trace.WriteJSON(w, root)
		}
		return trace.WriteTree(w, title, root)
	case "blame":
		failed, stats := trace.Blame(traces, service)
		if asJSON {
			return trace.WriteJSON(w, map[string]any{"service": service, "failed": failed, "origins": stats})
		}
		return trace.WriteBlame(w, service, failed, stats)
	case "tree":
		t := trace.Find(traces, traceID)
		if t == nil {
			return fmt.Errorf("trace %q not found", traceID)
		}
		return trace.WriteTraceTree(w, t)
	}
	return fmt.Errorf("unknown command %q", cmd)
}

func loadAll(files []string, stdin io.Reader, f trace.Format) ([]*trace.Span, error) {
	if len(files) == 0 {
		files = []string{"-"}
	}
	var all []*trace.Span
	for _, name := range files {
		var r io.Reader = stdin
		if name != "-" {
			fh, err := os.Open(name)
			if err != nil {
				return nil, err
			}
			defer fh.Close()
			r = fh
		}
		spans, err := trace.Load(r, f)
		if err != nil {
			if name == "-" {
				name = "stdin"
			}
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		all = append(all, spans...)
	}
	return all, nil
}
