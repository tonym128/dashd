package main

// The push agent's outbox: batches the server could not take, kept on disk
// until it can.
//
// Without it, a failed batch is simply not acknowledged: the scanner leaves
// the cursors where they were and reads the same log lines again on the next
// pass. That is durable only as long as the logs are. A laptop that is offline
// for a week while an agent rotates or deletes old sessions would lose them.
// With the outbox, a batch that fails for a reason that can pass (no network,
// the server restarting, a 5xx, rate limiting, a token being fixed) is written
// here, already encoded, and counts as delivered as far as the cursors go.
// Every pass sends the queue, oldest first, before anything new, so the
// server sees appends in the order they happened.
//
// A batch the server refuses outright (400, 413, ...) is not queued: it would
// fail the same way forever and block everything behind it. The queue is also
// capped; once full, the agent goes back to leaving cursors unacknowledged.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	outboxMaxFiles = 2000
	outboxMaxBytes = 256 << 20
)

// errOutboxFull means a batch could not be queued because the outbox is at
// its cap.
var errOutboxFull = errors.New("the push outbox is full")

type outbox struct {
	dir      string
	maxFiles int
	maxBytes int64
}

func newOutbox(dir string) *outbox {
	return &outbox{dir: dir, maxFiles: outboxMaxFiles, maxBytes: outboxMaxBytes}
}

// outboxDir is where a push agent whose state lives in stateDB queues.
func outboxDir(stateDB string) string {
	return filepath.Join(filepath.Dir(stateDB), "push-outbox")
}

// proxyOutboxDir is where dashd proxy queues: its own directory, so a push
// agent and a proxy on one machine never number files in the same queue.
func proxyOutboxDir(db string) string {
	return filepath.Join(filepath.Dir(db), "proxy-outbox")
}

// entries lists the queued batches, oldest first.
func (o *outbox) entries() ([]string, int64, error) {
	des, err := os.ReadDir(o.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	var names []string
	var size int64
	for _, de := range des {
		if !de.Type().IsRegular() || !strings.HasSuffix(de.Name(), ".json.gz") {
			continue
		}
		if info, err := de.Info(); err == nil {
			size += info.Size()
		}
		names = append(names, de.Name())
	}
	sort.Strings(names)
	return names, size, nil
}

// put queues one encoded batch after everything already queued. The file is
// written under a temporary name and renamed, so a crash never leaves half a
// batch to be sent.
func (o *outbox) put(gz []byte) error {
	names, size, err := o.entries()
	if err != nil {
		return err
	}
	if len(names) >= o.maxFiles || size+int64(len(gz)) > o.maxBytes {
		return errOutboxFull
	}
	if err := os.MkdirAll(o.dir, 0o700); err != nil {
		return err
	}
	next := int64(1)
	if len(names) > 0 {
		last, _ := strconv.ParseInt(strings.TrimSuffix(names[len(names)-1], ".json.gz"), 10, 64)
		next = last + 1
	}
	tmp, err := os.CreateTemp(o.dir, ".batch-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(gz); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(o.dir, fmt.Sprintf("%020d.json.gz", next)))
}

// drain sends each queued batch in order with send, removing each one the
// server takes. It stops at the first that fails for a reason that can pass,
// leaving it and the rest queued. A batch refused outright is set aside as
// .rejected, so it does not block the queue, and reported.
func (o *outbox) drain(send func([]byte) error) (sent int, err error) {
	names, _, err := o.entries()
	if err != nil {
		return 0, err
	}
	var rejected []error
	for _, name := range names {
		path := filepath.Join(o.dir, name)
		gz, err := os.ReadFile(path)
		if err != nil {
			return sent, err
		}
		if err := send(gz); err != nil {
			if retryable(err) {
				return sent, err
			}
			_ = os.Rename(path, path+".rejected")
			rejected = append(rejected, fmt.Errorf("queued batch %s refused: %w", name, err))
			continue
		}
		if err := os.Remove(path); err != nil {
			return sent, err
		}
		sent++
	}
	return sent, errors.Join(rejected...)
}

// pushError is a failed ingest request, with whether trying again later
// could succeed.
type pushError struct {
	err       error
	temporary bool
}

func (e *pushError) Error() string { return e.err.Error() }
func (e *pushError) Unwrap() error { return e.err }

// retryable reports whether err is a push failure worth queueing: no
// response at all, or a status that can change (408, 429, 401, 403, 5xx).
func retryable(err error) bool {
	var pe *pushError
	return errors.As(err, &pe) && pe.temporary
}

// temporaryStatus is whether a response status can turn into a success later
// without the request changing.
func temporaryStatus(code int) bool {
	switch {
	case code >= 500:
		return true
	case code == 408, code == 429, code == 401, code == 403:
		return true
	}
	return false
}
