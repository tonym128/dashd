package proxy

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

// http.Transport reads the request body once more after its last byte, to see
// that it ends there, and drops the upstream connection when that read fails.
// A quick upstream is already answering by then, so the body must stay
// readable after the response has started.
func TestRequestBodyStaysReadableWhileResponding(t *testing.T) {
	const reqBody = `{"model":"m","stream":true}`
	upstream, _ := url.Parse("http://upstream.invalid")
	for _, path := range []string{"/v1/chat/completions", "/v1/embeddings"} {
		t.Run(path, func(t *testing.T) {
			late := errors.New("never read")
			p, err := New(Config{Upstream: upstream, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if _, err := io.ReadFull(r.Body, make([]byte, len(reqBody))); err != nil {
					return nil, err
				}
				reads := 0
				body := readFunc(func(b []byte) (int, error) {
					if reads++; reads == 1 {
						return copy(b, "data: [DONE]\n\n"), nil
					}
					// The first chunk has been flushed to the client.
					_, late = r.Body.Read(make([]byte, 1))
					return 0, io.EOF
				})
				return &http.Response{StatusCode: http.StatusOK, ProtoMajor: 1, ProtoMinor: 1, ContentLength: -1,
					Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(body), Request: r}, nil
			})})
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(p)
			resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader(reqBody))
			if err != nil {
				t.Fatal(err)
			}
			_, err = io.ReadAll(resp.Body)
			resp.Body.Close()
			srv.Close() // waits for the handler, which wrote late
			if err != nil {
				t.Errorf("reading the response: %v", err)
			}
			if late != io.EOF {
				t.Errorf("reading past the end of the request body: %v, want EOF", late)
			}
		})
	}
}
