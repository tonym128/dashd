package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/tonym128/dashd/internal/limits"
)

// Live updates: GET /api/events is a server-sent event stream that tells an
// open page the stored data has changed.
//
// It carries a version and nothing else. A page that hears of a version it does
// not hold fetches itself again, through the same handler, filters and
// visibility rules as any other load, so there is no second way to read usage.
//
// Nothing here runs unless a page is connected: no goroutine, no timer, no
// polling of the database. A stream lives in its request's own goroutine.

const eventsPath = "/api/events"

const (
	// maxEventStreams bounds the connections pages may hold open in total.
	maxEventStreams = 256
	// maxStreamsPerBrowser leaves a browser connections to load pages with:
	// under HTTP/1.1 it opens at most six to one server, over all its tabs.
	maxStreamsPerBrowser = 3
	// streamWriteGrace is how long a write may take before the connection is
	// given up on.
	streamWriteGrace = 15 * time.Second
)

// changeFeed hands the current version to every connected page.
type changeFeed struct {
	// heartbeat is how often an idle stream repeats the version. It keeps
	// reverse proxies (nginx gives up after 60s of silence) from closing the
	// stream, lets a page notice a dead one, and bounds how long a stream
	// outlives the access it was opened with.
	heartbeat time.Duration
	// minGap is the least time between two events on one stream, so a burst
	// of pushes is a few events and not one for each.
	minGap time.Duration

	mu sync.Mutex
	// boot is random for each process, so a page notices a restart, across
	// which changes were not counted.
	boot      string
	count     uint64
	streams   map[*eventStream]struct{}
	byBrowser map[string]int
	done      chan struct{}
	closed    bool
}

type eventStream struct {
	browser string
	// wake holds at most one pending signal: the version is read when it is
	// sent, so signals that arrive meanwhile need no queue.
	wake chan struct{}
}

func newChangeFeed() *changeFeed {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return &changeFeed{
		heartbeat: 25 * time.Second,
		minGap:    2 * time.Second,
		boot:      hex.EncodeToString(b[:]),
		streams:   map[*eventStream]struct{}{},
		byBrowser: map[string]int{},
		done:      make(chan struct{}),
	}
}

func (f *changeFeed) version() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fmt.Sprintf("%s-%d", f.boot, f.count)
}

// publish records a change and wakes every stream. It never blocks, so a slow
// page cannot hold up a scan or an ingest.
func (f *changeFeed) publish() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.count++
	for st := range f.streams {
		select {
		case st.wake <- struct{}{}:
		default:
		}
	}
}

// open admits a stream, or reports the status to refuse it with.
func (f *changeFeed) open(browser string) (*eventStream, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed || len(f.streams) >= maxEventStreams {
		return nil, http.StatusServiceUnavailable
	}
	if browser != "" && f.byBrowser[browser] >= maxStreamsPerBrowser {
		return nil, http.StatusTooManyRequests
	}
	st := &eventStream{browser: browser, wake: make(chan struct{}, 1)}
	f.streams[st] = struct{}{}
	if browser != "" {
		f.byBrowser[browser]++
	}
	return st, http.StatusOK
}

func (f *changeFeed) leave(st *eventStream) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.streams, st)
	if st.browser == "" {
		return
	}
	if f.byBrowser[st.browser]--; f.byBrowser[st.browser] <= 0 {
		delete(f.byBrowser, st.browser)
	}
}

func (f *changeFeed) close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.closed = true
		close(f.done)
	}
}

// CloseStreams ends every live-update stream and refuses new ones. A graceful
// http.Server.Shutdown waits for open requests, and these never finish on
// their own, so register it with RegisterOnShutdown.
func (s *Server) CloseStreams() { s.feed.close() }

// handleEvents holds the connection open and writes the current version: at
// once, after each change, and as a heartbeat.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// Another site could not read the stream, but it could hold connections.
	if !sameOrigin(r) {
		http.Error(w, "cross-site request refused", http.StatusForbidden)
		return
	}
	// A random name the page keeps for its browser, only ever counted.
	browser := r.URL.Query().Get("browser")
	if len(browser) > 64 {
		http.Error(w, "invalid browser id", http.StatusBadRequest)
		return
	}
	st, code := s.feed.open(browser)
	if st == nil {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "live updates are not available now", code)
		return
	}
	defer s.feed.leave(st)

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store, no-transform")
	h.Set("X-Accel-Buffering", "no") // nginx would hold events back otherwise
	ctx := r.Context()
	rc := http.NewResponseController(w)
	send := func(prefix string) bool {
		// Checked before every event and heartbeat: access can be revoked, or
		// a session expire, long after the stream was opened.
		if !streamAllowed(ctx) {
			return false
		}
		// The server's write timeout is for a page, not for this. The deadline
		// always lies past the next write, because HTTP/2 resets a stream when
		// its deadline passes even with nothing being written.
		_ = rc.SetWriteDeadline(time.Now().Add(s.feed.heartbeat + streamWriteGrace))
		if _, err := fmt.Fprintf(w, "%sdata: %s\n\n", prefix, s.feed.version()); err != nil {
			return false
		}
		return rc.Flush() == nil
	}

	if !send("retry: 5000\n") {
		return
	}
	heartbeat := time.NewTimer(s.feed.heartbeat)
	defer heartbeat.Stop()
	for {
		sent := time.Now()
		select {
		case <-ctx.Done():
			return
		case <-s.feed.done:
			return
		case <-heartbeat.C:
		case <-st.wake:
			if wait := s.feed.minGap - time.Since(sent); wait > 0 {
				gap := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					gap.Stop()
					return
				case <-s.feed.done:
					gap.Stop()
					return
				case <-gap.C:
				}
			}
			// The version sent next covers whatever arrived in the gap.
			select {
			case <-st.wake:
			default:
			}
		}
		if !send("") {
			return
		}
		heartbeat.Reset(s.feed.heartbeat)
	}
}

// streamCheckKey is where the auth handler leaves a check that a stream's
// credentials still allow it.
type streamCheckKey struct{}

// withStreamCheck lets a long-lived response ask again what ServeHTTP decided
// when it began.
func (a *authHandler) withStreamCheck(r *http.Request) *http.Request {
	check := func(ctx context.Context) bool {
		need := a.required(ctx, r.URL.Path)
		if need == RoleNone {
			return true
		}
		id, _ := a.authenticate(r.WithContext(ctx))
		return roleAllows(id.role, need, r.URL.Path)
	}
	return r.WithContext(context.WithValue(r.Context(), streamCheckKey{}, check))
}

// streamAllowed reports whether the request may still be answered. A server
// configured with no authentication at all has no check.
func streamAllowed(ctx context.Context) bool {
	check, ok := ctx.Value(streamCheckKey{}).(func(context.Context) bool)
	return !ok || check(ctx)
}

// ProviderReadingsSaved tells the server that provider usage was stored
// outside it.
func (s *Server) ProviderReadingsSaved(machine string, rs []limits.Reading) {
	s.dropCachedPayloads()
	if s.readingsChanged(machine, rs) {
		s.feed.publish()
	}
}

// readingsChanged reports whether any reading moved. They are taken every few
// minutes however idle the machine is, which is not news to an open page.
func (s *Server) readingsChanged(machine string, rs []limits.Reading) bool {
	s.readingsMu.Lock()
	defer s.readingsMu.Unlock()
	if s.readings == nil || len(s.readings) > 1024 {
		s.readings = map[string]float64{}
	}
	changed := false
	for _, r := range rs {
		key := machine + "\x00" + r.Provider + "\x00" + r.Window
		if last, ok := s.readings[key]; !ok || last != r.Utilization {
			changed = true
		}
		s.readings[key] = r.Utilization
	}
	return changed
}
