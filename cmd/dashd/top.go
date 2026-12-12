package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/store"
	"github.com/tonym128/dashd/internal/tui"
	"github.com/tonym128/dashd/internal/web"
)

// localSource answers the terminal view's requests from the local database,
// through the dashboard's own handlers, so the figures are the dashboard's.
type localSource struct{ h http.Handler }

func (s localSource) Get(ctx context.Context, path string, q url.Values) ([]byte, error) {
	target := path
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	rec := &handlerRecorder{header: http.Header{}, status: http.StatusOK}
	s.h.ServeHTTP(rec, req)
	if rec.status != http.StatusOK {
		return nil, fmt.Errorf("%s: %d %s", path, rec.status, strings.TrimSpace(rec.body.String()))
	}
	return rec.body.Bytes(), nil
}

// handlerRecorder is the smallest http.ResponseWriter that keeps what it is given.
type handlerRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
	wrote  bool
}

func (r *handlerRecorder) Header() http.Header { return r.header }
func (r *handlerRecorder) WriteHeader(code int) {
	if !r.wrote {
		r.status, r.wrote = code, true
	}
}
func (r *handlerRecorder) Write(b []byte) (int, error) {
	r.wrote = true
	return r.body.Write(b)
}

type remoteSource struct{ c *remoteClient }

func (s remoteSource) Get(ctx context.Context, path string, q url.Values) ([]byte, error) {
	return s.c.do(ctx, http.MethodGet, withQueryString(path, q), nil)
}

// topOptions turns flags into the view's options. The period keys choose the
// dates, so -since and -until are not carried; the other filters are.
func topOptions(o options) (tui.Options, error) {
	start, ok := tui.PeriodIndex(o.period)
	if !ok {
		var keys []string
		for _, p := range tui.Periods {
			keys = append(keys, p.Key)
		}
		return tui.Options{}, fmt.Errorf("-period %q: want one of %s", o.period, strings.Join(keys, ", "))
	}
	base := filterQueryParams(o)
	base.Del("from")
	base.Del("to")
	return tui.Options{
		Base:   base,
		Period: start,
		// NO_COLOR is the common convention for turning colour off.
		Color: os.Getenv("NO_COLOR") == "",
	}, nil
}

// runTop runs `dashd top` against the local database, or a server when st is
// nil and -remote is set.
func runTop(ctx context.Context, o options, st *store.Store, stdout io.Writer, log *slog.Logger) error {
	opts, err := topOptions(o)
	if err != nil {
		return err
	}
	if st == nil {
		opts.Source = remoteSource{newRemoteClient(o.remote, readTokenForRemote(o))}
		if u, err := url.Parse(o.remote); err == nil && u.Host != "" {
			opts.Label = u.Host
		}
	} else {
		srv, err := web.New(st, log)
		if err != nil {
			return err
		}
		srv.Version = version
		srv.DailyBudget, srv.MonthlyBudget = o.dailyBudget, o.monthlyBudget
		if o.tagsFile != "" {
			if srv.Tags, err = web.LoadTags(o.tagsFile); err != nil {
				return err
			}
		}
		if srv.Limits, err = limits.Load(o.limitsFile); err != nil {
			return err
		}
		opts.Source = localSource{srv.Handler()}
		opts.Label = "local"
	}

	f, isFile := stdout.(*os.File)
	if o.once || !isFile || !tui.IsTerminal(f) || !tui.IsTerminal(os.Stdin) {
		// A pipe, a script or -once: one frame, plain unless asked.
		if !isFile || !tui.IsTerminal(f) {
			opts.Color = false
		}
		w, h := envInt("COLUMNS", 100), envInt("LINES", 40)
		return tui.Once(ctx, opts, stdout, w, h)
	}
	return tui.Run(ctx, opts, os.Stdin, f)
}

func envInt(name string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil && n > 0 {
		return n
	}
	return def
}
