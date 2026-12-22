package web

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/store"
)

// Notes on the spending chart: read at GET /api/notes, changed by an admin
// through POST /api/admin/notes.
//
// They are fetched by the page rather than put in its payload, because which
// notes there are depends on who is looking and the payload is cached for
// everyone.

type chartNotesDoc struct {
	Notes []store.ChartNote `json:"notes"`
	// CanEdit is whether this request could use POST /api/admin/notes.
	CanEdit bool `json:"can_edit"`
	// Today is the server's date, the latest a note can have.
	Today string `json:"today"`
	// Developers are the names a note can be about, for whoever may edit.
	Developers []string `json:"developers,omitempty"`
}

// handleNotesAPI serves GET /api/notes: the notes beside the filtered figures.
// A note about a developer is left out for anyone who may not see that
// developer, without saying that there is one.
func (s *Server) handleNotesAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx, q := r.Context(), r.URL.Query()
	filter, _, err := parseFilter(q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.applyTagFilter(ctx, &filter, q)
	vis, err := s.visibility(ctx)
	var all []store.ChartNote
	if err == nil {
		all, err = s.store.ChartNotes(ctx)
	}
	doc := chartNotesDoc{Notes: []store.ChartNote{}, CanEdit: adminAllowed(r), Today: s.Generated().Local().Format(time.DateOnly)}
	if err == nil && doc.CanEdit {
		var devs []store.Developer
		devs, err = s.store.Developers(ctx)
		for _, d := range devs {
			doc.Developers = append(doc.Developers, d.Name)
		}
	}
	if err != nil {
		s.log.Error("notes api failed", "error", err)
		http.Error(w, "could not read notes", http.StatusInternalServerError)
		return
	}
	for _, n := range all {
		if n.InFilter(filter) && (n.Scope != "developer" || vis.canSee(n.Name)) {
			doc.Notes = append(doc.Notes, n)
		}
	}
	writeJSON(w, doc)
}

// handleAdminNotes serves POST /api/admin/notes. Actions: "create" and
// "update" take day, text, scope and name (update also id, and replaces them
// all); "delete" takes id.
func (s *Server) handleAdminNotes(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
		ID     string `json:"id"`
		Day    string `json:"day"`
		Text   string `json:"text"`
		Scope  string `json:"scope"`
		Name   string `json:"name"`
	}
	if !s.adminChange(w, r, &req) {
		return
	}
	reply := map[string]any{"ok": true}
	switch req.Action {
	case "create", "update":
		if (req.Action == "update") != (req.ID != "") {
			http.Error(w, "update needs an id, and create takes none", http.StatusBadRequest)
			return
		}
		note, err := s.store.SaveChartNote(store.ChartNote{ID: req.ID, Day: req.Day, Text: req.Text,
			Scope: req.Scope, Name: req.Name}, s.Generated())
		var invalid store.InvalidChartNote
		switch {
		case errors.As(err, &invalid):
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		case errors.Is(err, store.ErrChartNoteNotFound):
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		case errors.Is(err, store.ErrChartNotesFull):
			http.Error(w, err.Error(), http.StatusConflict)
			return
		case err != nil:
			s.log.Error("save note failed", "error", err)
			http.Error(w, "could not save", http.StatusInternalServerError)
			return
		}
		req.ID, reply["note"] = note.ID, note
	case "delete":
		found, err := s.store.DeleteChartNote(req.ID)
		if err != nil {
			s.log.Error("delete note failed", "error", err)
			http.Error(w, "could not delete", http.StatusInternalServerError)
			return
		}
		if !found {
			http.Error(w, store.ErrChartNoteNotFound.Error(), http.StatusNotFound)
			return
		}
	default:
		http.Error(w, `action must be "create", "update" or "delete"`, http.StatusBadRequest)
		return
	}
	s.log.Info("admin changed a chart note", "by", s.actor(r), "action", req.Action, "id", req.ID)
	writeJSON(w, reply)
}

// maxDigestNotes keeps notes from crowding out a digest's figures.
const maxDigestNotes = 10

// digestNotes is the digest's Notes section, the latest notes of the period,
// or "" when there are none. A digest is posted to a channel or read by someone
// it does not know, so a note about a developer appears only in a digest asked
// for that developer, which guardDeveloperFilter has already allowed.
func digestNotes(all []store.ChartNote, f store.Filter) string {
	var notes []store.ChartNote
	for _, n := range all {
		if n.InFilter(f) && (n.Scope != "developer" || slices.Contains(f.Developers, n.Name)) {
			notes = append(notes, n)
		}
	}
	if len(notes) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n### Notes\n")
	if more := len(notes) - maxDigestNotes; more > 0 {
		fmt.Fprintf(&b, "- (%d earlier not shown)\n", more)
		notes = notes[more:]
	}
	for _, n := range notes {
		about := ""
		switch n.Scope {
		case "":
		case "project":
			about = " (project " + displayProject(n.Name) + ")"
		default:
			about = " (" + n.Scope + " " + n.Name + ")"
		}
		fmt.Fprintf(&b, "- %s — %s%s\n", n.Day, n.Text, about)
	}
	return b.String()
}
