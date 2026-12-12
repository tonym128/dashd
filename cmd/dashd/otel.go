package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/tonym128/dashd/internal/otel"
	"github.com/tonym128/dashd/internal/store"
)

// newOTelExporter builds the exporter from flags, falling back to the
// standard OTEL_* environment variables. Headers come only from a file or the
// environment, because they usually carry an API key and argv is readable by
// every local user.
func newOTelExporter(o options, st *store.Store, log *slog.Logger) (*otel.Exporter, error) {
	endpoint := o.otelEndpoint
	if endpoint == "" {
		endpoint = os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
	}
	if endpoint == "" {
		endpoint = otel.DefaultEndpoint
	}
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		return nil, fmt.Errorf("-otel-endpoint %q: want an http:// or https:// URL", endpoint)
	}
	headers, err := otel.ParseHeaders(o.otelHeaders)
	if err != nil {
		return nil, fmt.Errorf("otel headers: %w", err)
	}
	service := o.otelServiceName
	if service == "" {
		service = os.Getenv("OTEL_SERVICE_NAME")
	}
	exp := &otel.Exporter{
		Config: otel.Config{
			Endpoint:       endpoint,
			Headers:        headers,
			ServiceName:    service,
			ServiceVersion: version,
		},
		Store: st,
		Log:   log,
	}
	for _, s := range splitList(o.otelSignals) {
		switch s {
		case "traces":
			exp.Traces = true
		case "metrics":
			exp.Metrics = true
		default:
			return nil, fmt.Errorf("-otel-signals: unknown signal %q (want traces, metrics or both)", s)
		}
	}
	if !exp.Traces && !exp.Metrics {
		return nil, fmt.Errorf("-otel-signals: name traces, metrics or both")
	}
	return exp, nil
}

// runOTel is the one-shot `dashd otel`: send everything matching the filter
// flags that has not been sent, then report what went.
func runOTel(ctx context.Context, o options, st *store.Store, stdout io.Writer, log *slog.Logger) error {
	exp, err := newOTelExporter(o, st, log)
	if err != nil {
		return err
	}
	if exp.Filter, err = filterFromOptions(o); err != nil {
		return err
	}
	if o.otelReset {
		if o.out != "" {
			return fmt.Errorf("-otel-reset and -out together would forget the record of what was sent without sending anything")
		}
		if err := st.ResetOTelSent(); err != nil {
			return err
		}
	}
	if o.out != "" {
		var w io.Writer = stdout
		if o.out != "-" {
			f, err := os.Create(o.out)
			if err != nil {
				return err
			}
			defer f.Close()
			w = f
		}
		exp.DryRun = w
		res, err := exp.Run(ctx)
		if err != nil {
			return err
		}
		if o.out != "-" {
			fmt.Fprintf(stdout, "wrote the requests for %s and %s to %s; nothing was sent\n",
				plural(res.Calls, "call"), plural(res.Tools, "tool call"), o.out)
		}
		return nil
	}
	res, err := exp.Run(ctx)
	if err != nil {
		if res.Calls+res.Tools > 0 {
			return fmt.Errorf("sent %s and %s, then: %w", plural(res.Calls, "call"), plural(res.Tools, "tool call"), err)
		}
		return err
	}
	if res.Calls+res.Tools == 0 {
		fmt.Fprintln(stdout, "nothing new to export")
		return nil
	}
	fmt.Fprintf(stdout, "exported %s and %s to %s\n", plural(res.Calls, "call"), plural(res.Tools, "tool call"), exp.Endpoint)
	return nil
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
