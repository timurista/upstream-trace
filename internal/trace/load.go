package trace

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// Format names an input format.
type Format string

// Supported input formats.
const (
	FormatAuto   Format = "auto"
	FormatNDJSON Format = "ndjson" // one generic span record per line
	FormatJaeger Format = "jaeger" // Jaeger query API / UI JSON export
	FormatZipkin Format = "zipkin" // Zipkin v2 JSON span array
)

// ParseFormat validates a format name.
func ParseFormat(s string) (Format, error) {
	switch f := Format(strings.ToLower(strings.TrimSpace(s))); f {
	case FormatAuto, FormatNDJSON, FormatJaeger, FormatZipkin:
		return f, nil
	case "":
		return FormatAuto, nil
	default:
		return "", fmt.Errorf("unknown format %q (want auto, ndjson, jaeger or zipkin)", s)
	}
}

// Load reads spans from r in the given format. FormatAuto picks the format
// from the shape of the input.
func Load(r io.Reader, f Format) ([]*Span, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	if f == FormatAuto || f == "" {
		f = Detect(data)
	}
	switch f {
	case FormatNDJSON:
		return loadNDJSON(data)
	case FormatJaeger:
		return loadJaeger(data)
	case FormatZipkin:
		return loadZipkin(data)
	default:
		return nil, fmt.Errorf("unknown format %q", f)
	}
}

// Detect guesses the input format: a JSON array is Zipkin v2, a single JSON
// object with a "data" array is a Jaeger export, and anything else is NDJSON.
func Detect(data []byte) Format {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return FormatNDJSON
	}
	if trimmed[0] == '[' {
		return FormatZipkin
	}
	var probe struct {
		Data json.RawMessage `json:"data"`
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&probe); err == nil && !dec.More() && len(probe.Data) > 0 && probe.Data[0] == '[' {
		return FormatJaeger
	}
	return FormatNDJSON
}

// ndjsonRecord is the generic per-line record. Field names follow common
// structured-logging conventions; several aliases are accepted.
type ndjsonRecord struct {
	TraceID      string          `json:"trace_id"`
	TraceIDAlt   string          `json:"traceId"`
	SpanID       string          `json:"span_id"`
	SpanIDAlt    string          `json:"spanId"`
	ParentID     string          `json:"parent_id"`
	ParentSpanID string          `json:"parent_span_id"`
	ParentIDAlt  string          `json:"parentId"`
	Service      string          `json:"service"`
	Operation    string          `json:"operation"`
	Name         string          `json:"name"`
	Start        json.RawMessage `json:"start"`
	Timestamp    json.RawMessage `json:"timestamp"`
	DurationMS   *float64        `json:"duration_ms"`
	DurationUS   *float64        `json:"duration_us"`
	Duration     json.RawMessage `json:"duration"`
	Error        json.RawMessage `json:"error"`
	Status       string          `json:"status"`
}

func loadNDJSON(data []byte) ([]*Span, error) {
	var spans []*Span
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	line := 0
	for sc.Scan() {
		line++
		text := bytes.TrimSpace(sc.Bytes())
		if len(text) == 0 || text[0] == '#' {
			continue
		}
		var rec ndjsonRecord
		if err := json.Unmarshal(text, &rec); err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		s := &Span{
			TraceID:   first(rec.TraceID, rec.TraceIDAlt),
			SpanID:    first(rec.SpanID, rec.SpanIDAlt),
			ParentID:  first(rec.ParentID, rec.ParentSpanID, rec.ParentIDAlt),
			Service:   rec.Service,
			Operation: first(rec.Operation, rec.Name),
		}
		if s.TraceID == "" || s.SpanID == "" {
			return nil, fmt.Errorf("line %d: trace_id and span_id are required", line)
		}
		if s.Service == "" {
			s.Service = UnknownService
		}
		var err error
		if s.Start, err = parseTime(firstRaw(rec.Start, rec.Timestamp)); err != nil {
			return nil, fmt.Errorf("line %d: start: %w", line, err)
		}
		switch {
		case rec.DurationMS != nil:
			s.Duration = time.Duration(*rec.DurationMS * float64(time.Millisecond))
		case rec.DurationUS != nil:
			s.Duration = time.Duration(*rec.DurationUS * float64(time.Microsecond))
		case len(rec.Duration) > 0:
			if s.Duration, err = parseDuration(rec.Duration); err != nil {
				return nil, fmt.Errorf("line %d: duration: %w", line, err)
			}
		}
		s.Error = truthy(rec.Error) || strings.EqualFold(rec.Status, "error")
		spans = append(spans, s)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return spans, nil
}

// Jaeger export: {"data": [{"traceID", "spans": [...], "processes": {...}}]}
type jaegerExport struct {
	Data []struct {
		TraceID string `json:"traceID"`
		Spans   []struct {
			TraceID       string `json:"traceID"`
			SpanID        string `json:"spanID"`
			OperationName string `json:"operationName"`
			References    []struct {
				RefType string `json:"refType"`
				TraceID string `json:"traceID"`
				SpanID  string `json:"spanID"`
			} `json:"references"`
			StartTime int64      `json:"startTime"` // microseconds since epoch
			Duration  int64      `json:"duration"`  // microseconds
			Tags      []keyValue `json:"tags"`
			ProcessID string     `json:"processID"`
		} `json:"spans"`
		Processes map[string]struct {
			ServiceName string `json:"serviceName"`
		} `json:"processes"`
	} `json:"data"`
}

type keyValue struct {
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}

func loadJaeger(data []byte) ([]*Span, error) {
	var exp jaegerExport
	if err := json.Unmarshal(data, &exp); err != nil {
		return nil, fmt.Errorf("jaeger export: %w", err)
	}
	var spans []*Span
	for _, tr := range exp.Data {
		for _, js := range tr.Spans {
			s := &Span{
				TraceID:   first(js.TraceID, tr.TraceID),
				SpanID:    js.SpanID,
				Operation: js.OperationName,
				Start:     time.UnixMicro(js.StartTime).UTC(),
				Duration:  time.Duration(js.Duration) * time.Microsecond,
				Service:   UnknownService,
			}
			if p, ok := tr.Processes[js.ProcessID]; ok && p.ServiceName != "" {
				s.Service = p.ServiceName
			}
			// Prefer CHILD_OF; fall back to the first reference of any kind.
			for _, ref := range js.References {
				if strings.EqualFold(ref.RefType, "CHILD_OF") {
					s.ParentID = ref.SpanID
					break
				}
			}
			if s.ParentID == "" && len(js.References) > 0 {
				s.ParentID = js.References[0].SpanID
			}
			for _, tag := range js.Tags {
				switch tag.Key {
				case "error":
					s.Error = s.Error || truthy(tag.Value)
				case "otel.status_code":
					var v string
					if json.Unmarshal(tag.Value, &v) == nil && strings.EqualFold(v, "ERROR") {
						s.Error = true
					}
				}
			}
			spans = append(spans, s)
		}
	}
	return spans, nil
}

// Zipkin v2: [{"traceId", "id", "parentId", "name", "timestamp", "duration",
// "localEndpoint": {"serviceName"}, "tags": {"error": "..."}}]
type zipkinSpan struct {
	TraceID       string `json:"traceId"`
	ID            string `json:"id"`
	ParentID      string `json:"parentId"`
	Name          string `json:"name"`
	Timestamp     int64  `json:"timestamp"` // microseconds since epoch
	Duration      int64  `json:"duration"`  // microseconds
	LocalEndpoint *struct {
		ServiceName string `json:"serviceName"`
	} `json:"localEndpoint"`
	Tags map[string]string `json:"tags"`
}

func loadZipkin(data []byte) ([]*Span, error) {
	var zs []zipkinSpan
	if err := json.Unmarshal(data, &zs); err != nil {
		return nil, fmt.Errorf("zipkin spans: %w", err)
	}
	spans := make([]*Span, 0, len(zs))
	for _, z := range zs {
		s := &Span{
			TraceID:   z.TraceID,
			SpanID:    z.ID,
			ParentID:  z.ParentID,
			Operation: z.Name,
			Start:     time.UnixMicro(z.Timestamp).UTC(),
			Duration:  time.Duration(z.Duration) * time.Microsecond,
			Service:   UnknownService,
		}
		if z.LocalEndpoint != nil && z.LocalEndpoint.ServiceName != "" {
			s.Service = z.LocalEndpoint.ServiceName
		}
		// Zipkin marks a failed span with an "error" tag of any value.
		if _, ok := z.Tags["error"]; ok {
			s.Error = true
		}
		spans = append(spans, s)
	}
	return spans, nil
}

func first(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func firstRaw(vals ...json.RawMessage) json.RawMessage {
	for _, v := range vals {
		if len(v) > 0 && string(v) != "null" {
			return v
		}
	}
	return nil
}

// parseTime accepts an RFC 3339 string or a number of microseconds since
// the epoch. A missing value is the zero time.
func parseTime(raw json.RawMessage) (time.Time, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return time.Time{}, nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return time.Time{}, err
		}
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return time.Time{}, err
		}
		return t.UTC(), nil
	}
	n, err := strconv.ParseFloat(string(raw), 64)
	if err != nil {
		return time.Time{}, err
	}
	return time.UnixMicro(int64(n)).UTC(), nil
}

// parseDuration accepts a Go duration string ("12ms") or a number of
// milliseconds.
func parseDuration(raw json.RawMessage) (time.Duration, error) {
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return 0, err
		}
		return time.ParseDuration(s)
	}
	n, err := strconv.ParseFloat(string(raw), 64)
	if err != nil {
		return 0, err
	}
	return time.Duration(n * float64(time.Millisecond)), nil
}

// truthy reads a JSON bool, or a string such as "true" or "1".
func truthy(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return b
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "true", "1", "yes", "error":
			return true
		}
	}
	return false
}
