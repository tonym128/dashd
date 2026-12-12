// Package otel turns stored calls into OpenTelemetry traces and metrics and
// sends them to a collector with OTLP over HTTP, encoded as JSON.
//
// It is written against the OTLP JSON wire format directly rather than the
// OpenTelemetry SDK, which would be dashd's first large dependency for what is
// two POSTs of plain JSON. The cost of that choice is that only OTLP/HTTP JSON
// is spoken: not gRPC, and not protobuf over HTTP. Every common collector and
// most backends accept JSON on /v1/traces and /v1/metrics.
//
// What is sent follows the OpenTelemetry semantic conventions for generative
// AI where one exists (gen_ai.*), and uses a dashd.* name where it does not.
// No prompt, response, tool argument or file content is ever sent: dashd
// does not store any.
package otel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
)

// DefaultEndpoint is where OTLP/HTTP listens unless told otherwise, as the
// OpenTelemetry exporter specification defines it.
const DefaultEndpoint = "http://localhost:4318"

// Config is where and as what to export.
type Config struct {
	// Endpoint is the collector's base URL; /v1/traces and /v1/metrics are
	// appended to it.
	Endpoint string
	// Headers are sent with every request, typically an API key.
	Headers map[string]string
	// ServiceName and ServiceVersion describe the resource sending data.
	ServiceName    string
	ServiceVersion string
	Client         *http.Client
}

// ParseHeaders reads the OTEL_EXPORTER_OTLP_HEADERS format: comma-separated
// key=value pairs whose values may be URL-encoded.
func ParseHeaders(s string) (map[string]string, error) {
	out := map[string]string{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, fmt.Errorf("header %q: want key=value", part)
		}
		dv, err := url.QueryUnescape(strings.TrimSpace(v))
		if err != nil {
			return nil, fmt.Errorf("header %q: %w", k, err)
		}
		out[k] = dv
	}
	return out, nil
}

// ---------------------------------------------------------------- wire types

// The OTLP JSON encoding: ids are lowercase hex, times and 64-bit integers
// are decimal strings, enums are numbers.

type kv struct {
	Key   string `json:"key"`
	Value anyV   `json:"value"`
}

type anyV struct {
	S *string  `json:"stringValue,omitempty"`
	I *string  `json:"intValue,omitempty"`
	D *float64 `json:"doubleValue,omitempty"`
	B *bool    `json:"boolValue,omitempty"`
}

func str(k, v string) kv          { return kv{Key: k, Value: anyV{S: &v}} }
func dbl(k string, v float64) kv  { return kv{Key: k, Value: anyV{D: &v}} }
func boolean(k string, v bool) kv { return kv{Key: k, Value: anyV{B: &v}} }
func integer(k string, v int64) kv {
	s := strconv.FormatInt(v, 10)
	return kv{Key: k, Value: anyV{I: &s}}
}

type resource struct {
	Attributes []kv `json:"attributes"`
}

type scope struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

type status struct {
	Code    int    `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// Span kinds and status codes, as numbered in the OTLP protocol.
const (
	kindInternal = 1
	kindClient   = 3
	statusError  = 2
)

type span struct {
	TraceID    string  `json:"traceId"`
	SpanID     string  `json:"spanId"`
	Name       string  `json:"name"`
	Kind       int     `json:"kind"`
	Start      string  `json:"startTimeUnixNano"`
	End        string  `json:"endTimeUnixNano"`
	Attributes []kv    `json:"attributes"`
	Status     *status `json:"status,omitempty"`
}

type tracesRequest struct {
	ResourceSpans []struct {
		Resource   resource `json:"resource"`
		ScopeSpans []struct {
			Scope scope  `json:"scope"`
			Spans []span `json:"spans"`
		} `json:"scopeSpans"`
	} `json:"resourceSpans"`
}

type point struct {
	Attributes []kv     `json:"attributes"`
	Start      string   `json:"startTimeUnixNano"`
	Time       string   `json:"timeUnixNano"`
	AsDouble   *float64 `json:"asDouble,omitempty"`
	AsInt      *string  `json:"asInt,omitempty"`
	// Histogram fields.
	Count  string    `json:"count,omitempty"`
	Sum    *float64  `json:"sum,omitempty"`
	Bucket []string  `json:"bucketCounts,omitempty"`
	Bounds []float64 `json:"explicitBounds,omitempty"`
}

// Delta temporality: each point covers only the interval since the export
// before it, so a backend adds points rather than taking the latest.
const temporalityDelta = 1

type sum struct {
	Points      []point `json:"dataPoints"`
	Temporality int     `json:"aggregationTemporality"`
	Monotonic   bool    `json:"isMonotonic"`
}

type histogram struct {
	Points      []point `json:"dataPoints"`
	Temporality int     `json:"aggregationTemporality"`
}

type metric struct {
	Name        string     `json:"name"`
	Description string     `json:"description,omitempty"`
	Unit        string     `json:"unit,omitempty"`
	Sum         *sum       `json:"sum,omitempty"`
	Histogram   *histogram `json:"histogram,omitempty"`
}

type metricsRequest struct {
	ResourceMetrics []struct {
		Resource     resource `json:"resource"`
		ScopeMetrics []struct {
			Scope   scope    `json:"scope"`
			Metrics []metric `json:"metrics"`
		} `json:"scopeMetrics"`
	} `json:"resourceMetrics"`
}

func nanos(t time.Time) string { return strconv.FormatInt(t.UnixNano(), 10) }

func (c Config) resource() resource {
	name := c.ServiceName
	if name == "" {
		name = "dashd"
	}
	attrs := []kv{str("service.name", name)}
	if c.ServiceVersion != "" {
		attrs = append(attrs, str("service.version", c.ServiceVersion))
	}
	return resource{Attributes: attrs}
}

func (c Config) scope() scope {
	return scope{Name: "github.com/tonym128/dashd", Version: c.ServiceVersion}
}

// ---------------------------------------------------------------- traces

// TraceID is a session's trace id: a hash of its uid, so every export of the
// same session lands in the same trace.
func TraceID(sessionUID string) string {
	h := sha256.Sum256([]byte("trace\x00" + sessionUID))
	return hex.EncodeToString(h[:16])
}

// spanID is stable for a record, so a record sent twice (after a lost
// response, say) is the same span and backends can drop the copy.
func spanID(kind, sessionUID, callKey string) string {
	h := sha256.Sum256([]byte(kind + "\x00" + sessionUID + "\x00" + callKey))
	return hex.EncodeToString(h[:8])
}

// common are the attributes every span and cost point shares.
func common(agent, project, machine, developer string) []kv {
	attrs := []kv{str("gen_ai.agent.name", agent), str("dashd.agent", agent)}
	if project != "" {
		attrs = append(attrs, str("dashd.project", project))
	}
	if machine != "" {
		attrs = append(attrs, str("dashd.machine", machine))
	}
	if developer != "" {
		attrs = append(attrs, str("dashd.developer", developer))
	}
	return attrs
}

// TracesBody builds an OTLP traces request: one span per call ("chat") and
// per tool call ("execute_tool"), each in its session's trace.
func (c Config) TracesBody(calls []store.OTelCall, tools []store.OTelTool) ([]byte, error) {
	spans := make([]span, 0, len(calls)+len(tools))
	for _, cl := range calls {
		end := time.Unix(cl.TS, 0)
		start := end.Add(-time.Duration(cl.LLMSeconds * float64(time.Second)))
		attrs := append(common(cl.Agent, cl.Project, cl.Machine, cl.Developer),
			str("gen_ai.operation.name", "chat"),
			str("gen_ai.provider.name", model.Provider(cl.Model)),
			str("gen_ai.request.model", cl.Model),
			str("gen_ai.response.model", cl.Model),
			str("gen_ai.conversation.id", cl.SessionUID),
			// Input counts the whole prompt, cached parts included, as the
			// conventions ask; the cached parts are also given on their own.
			integer("gen_ai.usage.input_tokens", cl.Input+cl.CacheRead+cl.CacheWrite),
			integer("gen_ai.usage.output_tokens", cl.Output),
			integer("gen_ai.usage.cache_read.input_tokens", cl.CacheRead),
			integer("gen_ai.usage.cache_creation.input_tokens", cl.CacheWrite),
			integer("dashd.usage.reasoning_tokens", cl.Reasoning),
			dbl("dashd.cost.usd", cl.Cost),
			boolean("dashd.priced", cl.Priced),
		)
		if cl.Subagent != "" {
			attrs = append(attrs, str("dashd.subagent", cl.Subagent))
		}
		spans = append(spans, span{
			TraceID:    TraceID(cl.SessionUID),
			SpanID:     spanID("call", cl.SessionUID, cl.CallKey),
			Name:       "chat " + cl.Model,
			Kind:       kindClient,
			Start:      nanos(start),
			End:        nanos(end),
			Attributes: attrs,
		})
	}
	for _, t := range tools {
		start := time.Unix(t.TS, 0)
		end := start.Add(time.Duration(t.Seconds * float64(time.Second)))
		attrs := append(common(t.Agent, t.Project, t.Machine, t.Developer),
			str("gen_ai.operation.name", "execute_tool"),
			str("gen_ai.tool.name", t.Tool),
			str("gen_ai.conversation.id", t.SessionUID),
		)
		sp := span{
			TraceID:    TraceID(t.SessionUID),
			SpanID:     spanID("tool", t.SessionUID, t.CallKey),
			Name:       "execute_tool " + t.Tool,
			Kind:       kindInternal,
			Start:      nanos(start),
			End:        nanos(end),
			Attributes: attrs,
		}
		if t.IsError {
			sp.Status = &status{Code: statusError, Message: "tool returned an error"}
			sp.Attributes = append(sp.Attributes, str("error.type", "tool_error"))
		}
		spans = append(spans, sp)
	}
	var req tracesRequest
	req.ResourceSpans = make([]struct {
		Resource   resource `json:"resource"`
		ScopeSpans []struct {
			Scope scope  `json:"scope"`
			Spans []span `json:"spans"`
		} `json:"scopeSpans"`
	}, 1)
	rs := &req.ResourceSpans[0]
	rs.Resource = c.resource()
	rs.ScopeSpans = make([]struct {
		Scope scope  `json:"scope"`
		Spans []span `json:"spans"`
	}, 1)
	rs.ScopeSpans[0].Scope = c.scope()
	rs.ScopeSpans[0].Spans = spans
	return json.Marshal(req)
}

// ---------------------------------------------------------------- metrics

// tokenBounds are the bucket boundaries the GenAI conventions recommend for
// gen_ai.client.token.usage.
var tokenBounds = []float64{1, 4, 16, 64, 256, 1024, 4096, 16384, 65536, 262144, 1048576, 4194304, 16777216, 67108864}

type hist struct {
	attrs  []kv
	count  int64
	sum    float64
	bucket []int64
}

func (h *hist) add(v float64) {
	h.count++
	h.sum += v
	i := sort.SearchFloat64s(tokenBounds, v) // first bound >= v: OTLP buckets are (prev, bound]
	h.bucket[i]++
}

type acc struct {
	attrs []kv
	cost  float64
	calls int64
	toks  [5]int64 // input, output, cache_read, cache_write, reasoning
}

var tokenTypes = [5]string{"input", "output", "cache_read", "cache_write", "reasoning"}

// key turns an attribute list into a map key.
func key(attrs []kv) string {
	var b strings.Builder
	for _, a := range attrs {
		b.WriteString(a.Key)
		b.WriteByte('=')
		if a.Value.S != nil {
			b.WriteString(*a.Value.S)
		}
		b.WriteByte(0)
	}
	return b.String()
}

// MetricsBody builds an OTLP metrics request covering the calls given, as
// delta points over [start, end): the calls first seen since the last export.
//
//   - gen_ai.client.token.usage: the conventions' histogram of tokens per call,
//     by model and token type (input or output).
//   - dashd.cost: dollars at list price, by model, agent, project, machine and
//     developer.
//   - dashd.tokens: tokens by the same, and by dashd.token.type (input,
//     output, cache_read, cache_write, reasoning).
//   - dashd.calls: the number of calls, by the same.
//
// It returns nil when there are no calls, because a delta of nothing need not
// be sent.
func (c Config) MetricsBody(calls []store.OTelCall, start, end time.Time) ([]byte, error) {
	if len(calls) == 0 {
		return nil, nil
	}
	hists := map[string]*hist{}
	var histOrder []string
	accs := map[string]*acc{}
	var accOrder []string
	for _, cl := range calls {
		provider := model.Provider(cl.Model)
		for _, tt := range []struct {
			typ string
			v   int64
		}{{"input", cl.Input + cl.CacheRead + cl.CacheWrite}, {"output", cl.Output}} {
			attrs := []kv{
				str("gen_ai.operation.name", "chat"),
				str("gen_ai.provider.name", provider),
				str("gen_ai.request.model", cl.Model),
				str("gen_ai.token.type", tt.typ),
				str("gen_ai.agent.name", cl.Agent),
			}
			k := key(attrs)
			h := hists[k]
			if h == nil {
				h = &hist{attrs: attrs, bucket: make([]int64, len(tokenBounds)+1)}
				hists[k] = h
				histOrder = append(histOrder, k)
			}
			h.add(float64(tt.v))
		}
		attrs := append([]kv{
			str("gen_ai.provider.name", provider),
			str("gen_ai.request.model", cl.Model),
		}, common(cl.Agent, cl.Project, cl.Machine, cl.Developer)...)
		k := key(attrs)
		a := accs[k]
		if a == nil {
			a = &acc{attrs: attrs}
			accs[k] = a
			accOrder = append(accOrder, k)
		}
		a.cost += cl.Cost
		a.calls++
		for i, v := range [5]int64{cl.Input, cl.Output, cl.CacheRead, cl.CacheWrite, cl.Reasoning} {
			a.toks[i] += v
		}
	}

	st, en := nanos(start), nanos(end)
	tokenHist := histogram{Temporality: temporalityDelta}
	for _, k := range histOrder {
		h := hists[k]
		s := h.sum
		buckets := make([]string, len(h.bucket))
		for i, n := range h.bucket {
			buckets[i] = strconv.FormatInt(n, 10)
		}
		tokenHist.Points = append(tokenHist.Points, point{
			Attributes: h.attrs, Start: st, Time: en,
			Count: strconv.FormatInt(h.count, 10), Sum: &s, Bucket: buckets, Bounds: tokenBounds,
		})
	}
	cost := sum{Temporality: temporalityDelta, Monotonic: true}
	tokens := sum{Temporality: temporalityDelta, Monotonic: true}
	count := sum{Temporality: temporalityDelta, Monotonic: true}
	for _, k := range accOrder {
		a := accs[k]
		v := a.cost
		cost.Points = append(cost.Points, point{Attributes: a.attrs, Start: st, Time: en, AsDouble: &v})
		n := strconv.FormatInt(a.calls, 10)
		count.Points = append(count.Points, point{Attributes: a.attrs, Start: st, Time: en, AsInt: &n})
		for i, typ := range tokenTypes {
			if a.toks[i] == 0 {
				continue
			}
			t := strconv.FormatInt(a.toks[i], 10)
			attrs := append(append([]kv{}, a.attrs...), str("dashd.token.type", typ))
			tokens.Points = append(tokens.Points, point{Attributes: attrs, Start: st, Time: en, AsInt: &t})
		}
	}
	metrics := []metric{
		{Name: "gen_ai.client.token.usage", Unit: "{token}", Description: "Tokens used per model call.", Histogram: &tokenHist},
		{Name: "dashd.cost", Unit: "USD", Description: "Spend at list price.", Sum: &cost},
		{Name: "dashd.tokens", Unit: "{token}", Description: "Tokens by kind.", Sum: &tokens},
		{Name: "dashd.calls", Unit: "{call}", Description: "Model calls.", Sum: &count},
	}

	var req metricsRequest
	req.ResourceMetrics = make([]struct {
		Resource     resource `json:"resource"`
		ScopeMetrics []struct {
			Scope   scope    `json:"scope"`
			Metrics []metric `json:"metrics"`
		} `json:"scopeMetrics"`
	}, 1)
	rm := &req.ResourceMetrics[0]
	rm.Resource = c.resource()
	rm.ScopeMetrics = make([]struct {
		Scope   scope    `json:"scope"`
		Metrics []metric `json:"metrics"`
	}, 1)
	rm.ScopeMetrics[0].Scope = c.scope()
	rm.ScopeMetrics[0].Metrics = metrics
	return json.Marshal(req)
}

// ---------------------------------------------------------------- sending

// Post sends one OTLP request body to path (/v1/traces or /v1/metrics). Any
// status but 2xx is an error, with the start of the collector's answer.
func (c Config) Post(ctx context.Context, path string, body []byte) error {
	endpoint := strings.TrimRight(c.Endpoint, "/")
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range c.Headers {
		req.Header.Set(k, v)
	}
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("otlp %s: %w", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("otlp %s: %s: %s", path, resp.Status, strings.TrimSpace(string(msg)))
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}
