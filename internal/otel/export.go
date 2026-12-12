package otel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"time"

	"github.com/tonym128/dashd/internal/store"
)

// metricsMetaKey holds the end of the last metrics interval sent, in Unix
// nanoseconds, so the next delta starts where it stopped.
const metricsMetaKey = "otel_metrics_until"

// DefaultBatch is how many calls, and how many tool calls, go in one request.
const DefaultBatch = 1000

// Exporter sends what the store holds and the collector has not yet had.
type Exporter struct {
	Config
	Store  *store.Store
	Filter store.Filter
	// Traces and Metrics pick the signals to send.
	Traces, Metrics bool
	Batch           int
	// DryRun, when set, receives the first batch's request bodies instead of
	// the collector, and nothing is marked as sent.
	DryRun io.Writer
	Now    func() time.Time
	Log    *slog.Logger
}

// Result counts what one Run sent.
type Result struct {
	Calls, Tools int
}

// Run sends batches until nothing is left, or until the first failure. A
// batch is marked as sent only after the collector has accepted every request
// in it, so a failure is retried on the next run; the worst case after a lost
// response is a span sent twice, with the same id.
func (e *Exporter) Run(ctx context.Context) (Result, error) {
	var res Result
	if !e.Traces && !e.Metrics {
		return res, fmt.Errorf("nothing to export: traces and metrics are both off")
	}
	batch := e.Batch
	if batch <= 0 {
		batch = DefaultBatch
	}
	now := e.Now
	if now == nil {
		now = time.Now
	}
	for {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		calls, err := e.Store.UnsentOTelCalls(ctx, e.Filter, batch)
		if err != nil {
			return res, err
		}
		var tools []store.OTelTool
		if e.Traces {
			if tools, err = e.Store.UnsentOTelTools(ctx, e.Filter, batch); err != nil {
				return res, err
			}
		}
		if len(calls) == 0 && len(tools) == 0 {
			return res, nil
		}
		end := now()
		start, err := e.metricsStart(calls, end)
		if err != nil {
			return res, err
		}
		if err := e.send(ctx, calls, tools, start, end); err != nil {
			return res, err
		}
		if e.DryRun != nil {
			res.Calls += len(calls)
			res.Tools += len(tools)
			return res, nil
		}
		if err := e.Store.MarkOTelSent(calls, tools, end); err != nil {
			return res, err
		}
		if e.Metrics && len(calls) > 0 {
			if err := e.Store.SetMeta(metricsMetaKey, strconv.FormatInt(end.UnixNano(), 10)); err != nil {
				return res, err
			}
		}
		res.Calls += len(calls)
		res.Tools += len(tools)
		if e.Log != nil {
			e.Log.Debug("otel batch sent", "calls", len(calls), "tools", len(tools))
		}
		if len(calls) < batch && len(tools) < batch {
			return res, nil
		}
	}
}

// metricsStart is where this delta interval begins: where the last one ended
// or, on the first export, at the oldest call being sent. It is always before
// end, as a delta point needs.
func (e *Exporter) metricsStart(calls []store.OTelCall, end time.Time) (time.Time, error) {
	var start time.Time
	v, err := e.Store.Meta(metricsMetaKey)
	if err != nil {
		return start, err
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
		start = time.Unix(0, n)
	} else {
		for _, c := range calls {
			if t := time.Unix(c.TS, 0); start.IsZero() || t.Before(start) {
				start = t
			}
		}
	}
	if start.IsZero() || !start.Before(end) {
		start = end.Add(-time.Nanosecond)
	}
	return start, nil
}

func (e *Exporter) send(ctx context.Context, calls []store.OTelCall, tools []store.OTelTool, start, end time.Time) error {
	type request struct {
		path string
		body []byte
	}
	var reqs []request
	if e.Traces {
		body, err := e.TracesBody(calls, tools)
		if err != nil {
			return err
		}
		reqs = append(reqs, request{"/v1/traces", body})
	}
	if e.Metrics {
		body, err := e.MetricsBody(calls, start, end)
		if err != nil {
			return err
		}
		if body != nil {
			reqs = append(reqs, request{"/v1/metrics", body})
		}
	}
	for _, r := range reqs {
		if e.DryRun != nil {
			out, err := json.Marshal(struct {
				Path string          `json:"path"`
				Body json.RawMessage `json:"body"`
			}{r.path, r.body})
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(e.DryRun, "%s\n", out); err != nil {
				return err
			}
			continue
		}
		if err := e.Post(ctx, r.path, r.body); err != nil {
			return err
		}
	}
	return nil
}

// Loop runs an export every interval until ctx ends, logging failures rather
// than stopping, so a collector that is down for a while catches up when it
// returns.
func (e *Exporter) Loop(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		res, err := e.Run(ctx)
		if e.Log != nil {
			if err != nil && ctx.Err() == nil {
				e.Log.Warn("otel export failed; will retry", "error", err, "sent_calls", res.Calls)
			} else if res.Calls+res.Tools > 0 {
				e.Log.Info("otel export", "calls", res.Calls, "tool_calls", res.Tools)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
