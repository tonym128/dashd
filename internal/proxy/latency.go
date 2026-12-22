package proxy

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"iter"
	"net/http"
	"net/http/httptrace"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Latency is measured without touching the stream: Write notes when each piece
// of the response arrived from the upstream, and the pieces are only looked
// into once the response is over. Both figures count from the moment the proxy
// starts forwarding the request, after any budget check, so they include
// connecting and sending the request body:
//
//   - response time: until the last byte of the response arrived.
//   - first token: until the first event carrying generated content (text,
//     reasoning or a tool call) had arrived in full. Role, usage and keep-alive
//     events do not count. Only a streamed response has one.
//
// Neither is reported for a call whose timing would mislead: see measure.

// maxMarks bounds the arrival times kept per response. The first token comes
// within the first few writes; a stream that has not produced one by then goes
// without a first-token time.
const maxMarks = 4096

// mark is when the response had reached end bytes.
type mark struct {
	end int
	at  time.Duration
}

// attempts counts the connections the transport used for a request. More than
// one means it silently retried.
type attempts struct{ n atomic.Int32 }

func (a *attempts) trace(r *http.Request) *http.Request {
	return r.WithContext(httptrace.WithClientTrace(r.Context(), &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { a.n.Add(1) },
	}))
}

// clientRetry reports whether the client says this request repeats a failed
// one, as the OpenAI and Anthropic SDKs do.
func clientRetry(h http.Header) bool {
	n, err := strconv.Atoi(strings.TrimSpace(h.Get("X-Stainless-Retry-Count")))
	return err == nil && n > 0
}

// measure returns the response time and time to first token in seconds, nil
// for what was not measured. A response that failed part-way, that the client
// did not receive in full or that never reached its protocol's end has neither.
// wire is the body as received, body the same after decompression.
func (w *captureResponseWriter) measure(kind endpointKind, contentType string, gzipped bool, wire, body []byte) (response, firstToken *float64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	streamed := isStreamed(kind, contentType, body)
	if w.writeFailed || !finished(kind, streamed, body) {
		return nil, nil
	}
	if response = seconds(w.last); response == nil || !streamed {
		return response, nil
	}
	if w.dropped {
		wire = wire[:w.head.Len()]
	}
	pieces := arrivals(wire, w.marks)
	if gzipped {
		pieces = gunzipArrivals(wire, w.marks)
	}
	if at, ok := firstTokenAt(kind, pieces); ok {
		firstToken = seconds(at)
	}
	return response, firstToken
}

// seconds converts a measurement, nil when it is not positive: a clock that
// did not move measured nothing.
func seconds(d time.Duration) *float64 {
	d = d.Round(time.Microsecond)
	if d <= 0 {
		return nil
	}
	s := d.Seconds()
	return &s
}

// arrivals yields the pieces of an uncompressed body with their arrival times.
func arrivals(wire []byte, marks []mark) iter.Seq2[[]byte, time.Duration] {
	return func(yield func([]byte, time.Duration) bool) {
		from := 0
		for _, m := range marks {
			end := min(m.end, len(wire))
			if from < end && !yield(wire[from:end], m.at) {
				return
			}
			from = max(from, end)
		}
	}
}

// gunzipArrivals yields decompressed pieces, each timed by the arrival of the
// last compressed byte it needed.
func gunzipArrivals(wire []byte, marks []mark) iter.Seq2[[]byte, time.Duration] {
	return func(yield func([]byte, time.Duration) bool) {
		src := bytes.NewReader(wire)
		// bytes.Reader is an io.ByteReader, so gzip reads no further ahead
		// than it has to and src.Len says exactly what it has used.
		gz, err := gzip.NewReader(src)
		if err != nil {
			return
		}
		defer gz.Close()
		buf := make([]byte, 32<<10)
		for {
			n, err := gz.Read(buf)
			if n > 0 {
				used := len(wire) - src.Len()
				i := sort.Search(len(marks), func(i int) bool { return marks[i].end >= used })
				if i == len(marks) || !yield(buf[:n], marks[i].at) {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}
}

// firstTokenAt finds when the first line carrying generated content was complete.
func firstTokenAt(kind endpointKind, pieces iter.Seq2[[]byte, time.Duration]) (time.Duration, bool) {
	var line []byte
	var last time.Duration
	for piece, at := range pieces {
		last = at
		for {
			i := bytes.IndexByte(piece, '\n')
			if i < 0 {
				line = append(line, piece...)
				break
			}
			line = append(line, piece[:i]...)
			if carriesContent(kind, line) {
				return at, true
			}
			line, piece = line[:0], piece[i+1:]
		}
	}
	return last, carriesContent(kind, line)
}

// carriesContent reports whether one line of a stream holds generated output.
func carriesContent(kind endpointKind, line []byte) bool {
	payload := eventPayload(kind, line)
	if len(payload) == 0 || payload[0] != '{' {
		return false
	}
	var ev struct {
		Type string `json:"type"`
		// Anthropic sends an object here, the Responses API a string.
		Delta        json.RawMessage `json:"delta"`
		ContentBlock struct {
			Type string `json:"type"`
			Data string `json:"data"`
		} `json:"content_block"`
		Item struct {
			Type string `json:"type"`
		} `json:"item"`
		Choices []struct {
			Text  json.RawMessage            `json:"text"`
			Delta map[string]json.RawMessage `json:"delta"`
		} `json:"choices"`
		Message  map[string]json.RawMessage `json:"message"`
		Response json.RawMessage            `json:"response"`
		Thinking json.RawMessage            `json:"thinking"`
	}
	if json.Unmarshal(payload, &ev) != nil {
		return false
	}
	switch kind {
	case endpointAnthropic:
		switch ev.Type {
		case "content_block_start":
			// A tool call opens with its name, redacted reasoning with its data.
			return strings.HasSuffix(ev.ContentBlock.Type, "tool_use") || ev.ContentBlock.Data != ""
		case "content_block_delta":
			var d map[string]json.RawMessage
			_ = json.Unmarshal(ev.Delta, &d)
			return anyValue(d, "text", "thinking", "partial_json")
		}
	case endpointOllama:
		return hasValue(ev.Response) || hasValue(ev.Thinking) || anyValue(ev.Message, "content", "thinking", "tool_calls")
	case endpointOpenAI:
		if ev.Type == "response.output_item.added" {
			return strings.HasSuffix(ev.Item.Type, "_call")
		}
		if strings.HasPrefix(ev.Type, "response.") {
			return strings.HasSuffix(ev.Type, ".delta") && hasValue(ev.Delta)
		}
		for _, c := range ev.Choices {
			if hasValue(c.Text) || anyValue(c.Delta, "content", "reasoning_content", "reasoning",
				"tool_calls", "function_call", "refusal", "audio") {
				return true
			}
		}
	}
	return false
}

func anyValue(m map[string]json.RawMessage, keys ...string) bool {
	for _, k := range keys {
		if hasValue(m[k]) {
			return true
		}
	}
	return false
}

func hasValue(raw json.RawMessage) bool {
	switch string(raw) {
	case "", "null", `""`, "[]", "{}":
		return false
	}
	return true
}

// eventPayload is the JSON (or [DONE]) in a line of an SSE or NDJSON stream,
// empty for any other line.
func eventPayload(kind endpointKind, line []byte) []byte {
	line = bytes.TrimSpace(line)
	if kind == endpointOllama {
		return line
	}
	payload, ok := bytes.CutPrefix(line, []byte("data:"))
	if !ok {
		return nil
	}
	return bytes.TrimSpace(payload)
}

func isEventStream(contentType string, body []byte) bool {
	return strings.Contains(strings.ToLower(contentType), "text/event-stream") ||
		bytes.HasPrefix(body, []byte("data:")) || bytes.HasPrefix(body, []byte("event:"))
}

func isStreamed(kind endpointKind, contentType string, body []byte) bool {
	if kind == endpointOllama {
		return strings.Contains(strings.ToLower(contentType), "ndjson")
	}
	return isEventStream(contentType, bytes.TrimSpace(body))
}

// finished reports whether the response ran to the end its protocol defines.
// A stream cut off early, or one that ended in an error, can still carry token
// counts, but how long it took says nothing about the model.
func finished(kind endpointKind, streamed bool, body []byte) bool {
	body = bytes.TrimSpace(body)
	if !streamed {
		var doc struct {
			Error  json.RawMessage `json:"error"`
			Status string          `json:"status"` // Responses API
			Done   bool            `json:"done"`   // Ollama
		}
		if json.Unmarshal(body, &doc) != nil {
			return false
		}
		return !hasValue(doc.Error) && doc.Status != "failed" && doc.Status != "cancelled" &&
			(kind != endpointOllama || doc.Done)
	}
	// The end marker is among the last few events, and so is an error, which
	// some servers still follow with [DONE].
	ended := false
	for events := 0; len(body) > 0 && events < 4; {
		var line []byte
		if i := bytes.LastIndexByte(body, '\n'); i >= 0 {
			body, line = body[:i], body[i+1:]
		} else {
			body, line = nil, body
		}
		payload := eventPayload(kind, line)
		if len(payload) == 0 {
			continue
		}
		events++
		if string(payload) == "[DONE]" {
			ended = true
			continue
		}
		var ev struct {
			Type  string          `json:"type"`
			Error json.RawMessage `json:"error"`
			Done  bool            `json:"done"`
		}
		if json.Unmarshal(payload, &ev) != nil {
			continue
		}
		if hasValue(ev.Error) || ev.Type == "error" || ev.Type == "response.failed" {
			return false
		}
		switch ev.Type {
		case "message_stop", "response.completed", "response.incomplete":
			ended = true
		}
		ended = ended || (kind == endpointOllama && ev.Done)
	}
	return ended
}
