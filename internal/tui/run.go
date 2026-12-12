package tui

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"
)

// Key is one key press, decoded from the bytes a terminal sends.
type Key int

const (
	KeyNone Key = iota
	KeyQuit
	KeyLeft
	KeyRight
	KeyUp
	KeyDown
	KeyPageUp
	KeyPageDown
	KeyHome
	KeyEnd
	KeyTab
	KeyBackTab
	KeyRefresh
	// KeyView1 to KeyView6 jump to a table.
	KeyView1
)

// ParseKeys decodes a chunk of terminal input. An escape on its own, at the
// end of a chunk, is the Escape key; inside a sequence it is not.
func ParseKeys(b []byte) []Key {
	var keys []Key
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case c == 0x1b && i+1 < len(b) && (b[i+1] == '[' || b[i+1] == 'O'):
			// A control sequence: parameters, then one final byte. Unknown
			// ones are skipped whole, so their bytes are not read as keys.
			j := i + 2
			for j < len(b) && (b[j] < 0x40 || b[j] > 0x7e) {
				j++
			}
			if j >= len(b) {
				return keys
			}
			params, final := string(b[i+2:j]), b[j]
			i = j
			if k, ok := csiKey(params, final); ok {
				keys = append(keys, k)
			}
		case c == 0x1b && i == len(b)-1:
			keys = append(keys, KeyQuit)
		case c == 0x1b:
			// An unknown sequence: skip the rest of the chunk rather than
			// read its bytes as keys.
			return keys
		case c == 'q' || c == 'Q' || c == 3: // 3 is Ctrl-C
			keys = append(keys, KeyQuit)
		case c == '\t':
			keys = append(keys, KeyTab)
		case c == 'h':
			keys = append(keys, KeyLeft)
		case c == 'l':
			keys = append(keys, KeyRight)
		case c == 'k':
			keys = append(keys, KeyUp)
		case c == 'j':
			keys = append(keys, KeyDown)
		case c == 'r' || c == 'R':
			keys = append(keys, KeyRefresh)
		case c >= '1' && c <= '0'+byte(viewCount):
			keys = append(keys, KeyView1+Key(c-'1'))
		}
	}
	return keys
}

// csiKey maps a control sequence's parameters and final byte to a key.
func csiKey(params string, final byte) (Key, bool) {
	switch final {
	case 'A':
		return KeyUp, true
	case 'B':
		return KeyDown, true
	case 'C':
		return KeyRight, true
	case 'D':
		return KeyLeft, true
	case 'H':
		return KeyHome, true
	case 'F':
		return KeyEnd, true
	case 'Z':
		return KeyBackTab, true
	case '~':
		switch params {
		case "5":
			return KeyPageUp, true
		case "6":
			return KeyPageDown, true
		case "1", "7":
			return KeyHome, true
		case "4", "8":
			return KeyEnd, true
		}
	}
	return KeyNone, false
}

// Apply changes the state for a key. It reports whether the data must be
// fetched again (a new period or a refresh) and whether to quit.
func (st *State) Apply(k Key, d Data, h int) (reload, quit bool) {
	rows := visibleRows(d, h)
	n := len(d.Tables[st.View].Rows)
	switch k {
	case KeyQuit:
		return false, true
	case KeyLeft:
		st.Period = (st.Period + len(Periods) - 1) % len(Periods)
		st.Scroll = 0
		return true, false
	case KeyRight:
		st.Period = (st.Period + 1) % len(Periods)
		st.Scroll = 0
		return true, false
	case KeyRefresh:
		return true, false
	case KeyTab:
		st.View = (st.View + 1) % viewCount
		st.Scroll = 0
	case KeyBackTab:
		st.View = (st.View + viewCount - 1) % viewCount
		st.Scroll = 0
	case KeyUp:
		st.Scroll--
	case KeyDown:
		st.Scroll++
	case KeyPageUp:
		st.Scroll -= rows
	case KeyPageDown:
		st.Scroll += rows
	case KeyHome:
		st.Scroll = 0
	case KeyEnd:
		st.Scroll = n
	default:
		if k >= KeyView1 && k < KeyView1+Key(viewCount) {
			st.View = View(k - KeyView1)
			st.Scroll = 0
		}
	}
	n = len(d.Tables[st.View].Rows)
	st.Scroll = max(0, min(st.Scroll, n-rows))
	return false, false
}

// Options configure Run.
type Options struct {
	Source Source
	// Base holds the filters the view keeps across periods.
	Base url.Values
	// Period is the index in Periods to start on.
	Period int
	// Label names the source on the title line.
	Label   string
	Refresh time.Duration
	Color   bool
}

// PeriodIndex finds a period by key, such as 7d.
func PeriodIndex(key string) (int, bool) {
	for i, p := range Periods {
		if p.Key == key {
			return i, true
		}
	}
	return 0, false
}

// Once loads one frame and writes it w columns by h lines, for a pipe or a
// script.
func Once(ctx context.Context, o Options, out io.Writer, w, h int) error {
	d, err := Load(ctx, o.Source, o.Base, Periods[o.Period], time.Now())
	if err != nil {
		return err
	}
	st := State{Period: o.Period, Source: o.Label, Color: o.Color}
	// One frame needs no screen's worth of padding: draw only as tall as
	// the table, up to h.
	h = min(h, chromeLines(d)+len(d.Tables[st.View].Rows))
	lines := Render(st, d, w, h)
	// Trailing blank lines are padding for a full screen, not output.
	for len(lines) > 0 && strings.TrimSpace(strings.TrimSuffix(lines[len(lines)-1], clearEOL)) == "" {
		lines = lines[:len(lines)-1]
	}
	for _, l := range lines {
		if _, err := fmt.Fprintln(out, strings.TrimSuffix(l, clearEOL)); err != nil {
			return err
		}
	}
	return nil
}

type loaded struct {
	data   Data
	err    error
	period int
}

// Run draws the view full screen until the person quits or ctx ends. The
// terminal is put back as it was on every way out.
func Run(ctx context.Context, o Options, in, out *os.File) error {
	restore, err := makeRaw(in, out)
	if err != nil {
		return fmt.Errorf("terminal: %w", err)
	}
	defer restore()
	// The alternate screen keeps the shell's scrollback as it was.
	fmt.Fprint(out, "\x1b[?1049h\x1b[?25l")
	defer fmt.Fprint(out, "\x1b[?25h\x1b[?1049l")

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	keys := make(chan []byte, 16)
	go func() {
		buf := make([]byte, 64)
		for {
			n, err := in.Read(buf)
			if err != nil {
				close(keys)
				return
			}
			b := append([]byte(nil), buf[:n]...)
			select {
			case keys <- b:
			case <-ctx.Done():
				return
			}
		}
	}()

	results := make(chan loaded, 1)
	st := State{Period: o.Period, Source: o.Label, Color: o.Color}
	var data Data
	fetch := func() {
		st.Loading = true
		p := st.Period
		go func() {
			d, err := Load(ctx, o.Source, o.Base, Periods[p], time.Now())
			select {
			case results <- loaded{d, err, p}:
			case <-ctx.Done():
			}
		}()
	}
	refresh := o.Refresh
	if refresh <= 0 {
		refresh = 10 * time.Second
	}
	tick := time.NewTicker(refresh)
	defer tick.Stop()
	resize := time.NewTicker(250 * time.Millisecond)
	defer resize.Stop()

	w, h := 80, 24
	if cw, ch, err := size(out); err == nil && cw > 0 && ch > 0 {
		w, h = cw, ch
	}
	var last string
	draw := func() {
		frame := "\x1b[H" + strings.Join(Render(st, data, w, h), "\r\n") + "\x1b[J"
		if frame != last {
			_, _ = io.WriteString(out, frame)
			last = frame
		}
	}

	fetch()
	draw()
	for {
		select {
		case <-ctx.Done():
			return nil
		case b, ok := <-keys:
			if !ok {
				return nil
			}
			for _, k := range ParseKeys(b) {
				reload, quit := st.Apply(k, data, h)
				if quit {
					return nil
				}
				if reload && !st.Loading {
					fetch()
				} else if reload {
					// A fetch is under way for the old period; the result
					// is dropped and this one asked for when it lands.
					st.Loading = true
				}
			}
		case r := <-results:
			st.Loading = false
			if r.period != st.Period {
				fetch()
				break
			}
			if r.err != nil {
				st.Err = r.err.Error()
			} else {
				data, st.Err = r.data, ""
				st.Scroll = max(0, min(st.Scroll, len(data.Tables[st.View].Rows)-visibleRows(data, h)))
			}
		case <-tick.C:
			if !st.Loading {
				fetch()
			}
		case <-resize.C:
			if cw, ch, err := size(out); err == nil && cw > 0 && ch > 0 && (cw != w || ch != h) {
				w, h = cw, ch
				last = ""
			}
		}
		draw()
	}
}
