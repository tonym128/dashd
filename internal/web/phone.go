package web

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"sort"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/store"
)

// Installing dashd on a phone: the web app manifest, its icons, and /limits,
// the small page the installed app opens on.
//
// There is no service worker. Browsers install a page without one, and show
// their own offline screen; one here could only add a cache, and usage figures
// must not outlive the sign-in that was allowed to read them.

// appFiles maps the manifest and its icons, at the paths they are served at, to
// their embedded assets. They are public, like the sign-in page: a browser
// may fetch them without cookies. (The pages ask for the manifest with them, for
// a proxy in front of dashd that checks its own.) That is safe only because they
// are fixed files. Anything that depends on usage, as the
// favicon does, must not be added here.
var appFiles = map[string]string{
	"/manifest.webmanifest":  "manifest.webmanifest",
	"/icon-192.png":          "icon-192.png",
	"/icon-512.png":          "icon-512.png",
	"/icon-maskable-512.png": "icon-maskable-512.png",
	"/apple-touch-icon.png":  "apple-touch-icon.png",
}

func (s *Server) handleAppFile(w http.ResponseWriter, r *http.Request) {
	s.serveAsset(w, r, appFiles[r.URL.Path])
}

// phonePage is what limits.html renders from.
type phonePage struct {
	Generated string
	Timezone  string
	// Team says the figures cover everyone who uses this server.
	Team  bool
	Today burnCard
	// Yesterday is the spend by this time yesterday, which Today is compared with.
	Yesterday string
	Limits    []limitView
	// IconSVG is the usage-coloured mark, as in the dashboard's topbar.
	IconSVG template.HTML
}

// handleLimitsPage serves GET /limits: the plan-limit windows, tightest first,
// and today's spend. The figures and their rules are the dashboard's own.
func (s *Server) handleLimitsPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	data, err := s.phonePage(r.Context(), s.Generated())
	if err != nil {
		s.log.Error("limits page failed", "error", err)
		s.errorPage(w, http.StatusInternalServerError, "Could not read the database",
			fmt.Errorf("the scan may still be populating it; try again in a moment"))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := s.tmpl.ExecuteTemplate(w, "limits.html", data); err != nil {
		s.log.Error("template failed", "error", err)
	}
}

func (s *Server) phonePage(ctx context.Context, now time.Time) (phonePage, error) {
	var today burnWindow
	if err := s.store.ReadTx(ctx, func(st *store.Store) error {
		from := localDay(now).AddDate(0, 0, -1)
		daily, err := st.Daily(ctx, store.Filter{DateFrom: &from})
		if err != nil {
			return err
		}
		today = burnWindows(daily, now)[0]
		yesterday, err := yesterdayTotals(ctx, st, store.Filter{}, now)
		if err != nil {
			return err
		}
		today.comparePartDay(yesterday)
		return nil
	}); err != nil {
		return phonePage{}, err
	}
	statuses, err := s.limitStatuses(ctx, now)
	if err != nil {
		return phonePage{}, err
	}
	return phonePage{
		Generated: now.Local().Format("15:04"),
		Timezone:  tzName(now),
		Team:      s.teamEnabled(ctx),
		Today:     burnCards([]burnWindow{today})[0],
		Yesterday: usd(today.PriorCost),
		Limits:    limitViews(tightestFirst(statuses), now),
		IconSVG:   renderBrandMarkSVG(iconStateFromLimits(statuses, now)),
	}, nil
}

// tightestFirst orders windows by the share used, highest first. A window whose
// share is not known goes last.
func tightestFirst(statuses []limits.Status) []limits.Status {
	out := append([]limits.Status(nil), statuses...)
	share := func(st limits.Status) float64 {
		if pct, _, _, ok := limitReading(st); ok {
			return pct
		}
		return -1
	}
	sort.SliceStable(out, func(i, j int) bool { return share(out[i]) > share(out[j]) })
	return out
}
