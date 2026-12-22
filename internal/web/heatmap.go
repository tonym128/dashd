package web

import (
	"net/http"
	"time"

	"github.com/tonym128/dashd/internal/store"
)

// heatFigures is one cell's usage, in total or per occurrence of its weekday.
type heatFigures struct {
	Cost   float64 `json:"cost_usd"`
	Calls  float64 `json:"calls"`
	Tokens float64 `json:"total_tokens"`
}

func (f heatFigures) over(n int) *heatFigures {
	if n == 0 {
		return nil
	}
	d := float64(n)
	return &heatFigures{Cost: f.Cost / d, Calls: f.Calls / d, Tokens: f.Tokens / d}
}

type heatHour struct {
	Hour int `json:"hour"`
	// Occurrences is how many times the range held this hour of this weekday,
	// used or not; ActiveDays is how many of them had a call.
	Occurrences int         `json:"occurrences"`
	ActiveDays  int         `json:"active_days"`
	Total       heatFigures `json:"total"`
	// Average is Total per occurrence, null when the range never held the hour.
	Average *heatFigures `json:"average"`
}

type heatWeekday struct {
	Weekday string       `json:"weekday"`
	Days    int          `json:"days"`
	Total   heatFigures  `json:"total"`
	Average *heatFigures `json:"average"`
	Hours   []heatHour   `json:"hours"`
}

// heatmapDoc is GET /api/heatmap: always seven weekdays, Monday first, of 24
// hours each, in the server's timezone.
type heatmapDoc struct {
	Timezone string        `json:"timezone"`
	From     string        `json:"from,omitempty"`
	To       string        `json:"to,omitempty"`
	Weekdays []heatWeekday `json:"weekdays"`
	// Unpriced calls are in the grid at no cost; Undated ones have no
	// timestamp and are not in it at all.
	Unpriced int `json:"unpriced_calls"`
	Undated  int `json:"undated_calls"`
}

func newHeatmapDoc(h store.Heatmap, tz string) heatmapDoc {
	doc := heatmapDoc{Timezone: tz, Undated: h.Undated}
	if !h.From.IsZero() {
		doc.From, doc.To = h.From.Format(time.DateOnly), h.To.Format(time.DateOnly)
	}
	for wd, cells := range h.Cells {
		day := heatWeekday{Weekday: time.Weekday((wd + 1) % 7).String(), Days: h.Days[wd]}
		for hour, c := range cells {
			total := heatFigures{Cost: c.Cost, Calls: float64(c.Calls), Tokens: float64(c.Tokens)}
			day.Hours = append(day.Hours, heatHour{Hour: hour, Occurrences: c.Occurrences,
				ActiveDays: c.ActiveDays, Total: total, Average: total.over(c.Occurrences)})
			day.Total.Cost += total.Cost
			day.Total.Calls += total.Calls
			day.Total.Tokens += total.Tokens
			doc.Unpriced += c.Unpriced
		}
		day.Average = day.Total.over(day.Days)
		doc.Weekdays = append(doc.Weekdays, day)
	}
	return doc
}

// handleHeatmapAPI serves GET /api/heatmap, usage by weekday and hour, with
// the dashboard's usual filters. A ?developer= the viewer may not see is
// refused before it gets here (guardDeveloperFilter).
func (s *Server) handleHeatmapAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	filter, _, err := parseFilter(q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.applyTagFilter(r.Context(), &filter, q)
	now := s.Generated()
	var h store.Heatmap
	if err := s.store.ReadTx(r.Context(), func(st *store.Store) error {
		var err error
		h, err = st.Heatmap(r.Context(), filter, now, time.Local)
		return err
	}); err != nil {
		s.log.Error("heatmap api failed", "error", err)
		http.Error(w, "could not compute the heatmap", http.StatusInternalServerError)
		return
	}
	writeJSON(w, newHeatmapDoc(h, tzName(now)))
}
