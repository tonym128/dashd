package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"github.com/tonym128/dashd/internal/budget"
	"github.com/tonym128/dashd/internal/store"
)

// The Admin view's budgets, at /api/admin/budgets. There are two kinds:
//
//   - Soft budgets over all spend, per day and per month. They only alert, and
//     are kept in the database unless -daily-budget or -monthly-budget is set,
//     which wins.
//   - The proxy's budgets, which can throttle and block. They live in the
//     file given with -budgets-file, and this server edits that file and no
//     other: a proxy on another machine reads its own, which is why the reply
//     names the path and never claims a proxy has taken a change.

// SoftBudgets resolves the budgets over all spend: a flag above 0 wins over
// what was set in the dashboard.
func SoftBudgets(st *store.Store, dailyFlag, monthlyFlag float64) (daily, monthly float64, err error) {
	if daily = dailyFlag; daily <= 0 {
		if daily, err = st.SoftBudget(store.SoftDay); err != nil {
			return 0, 0, err
		}
	}
	if monthly = monthlyFlag; monthly <= 0 {
		if monthly, err = st.SoftBudget(store.SoftMonth); err != nil {
			return 0, 0, err
		}
	}
	return daily, monthly, nil
}

func (s *Server) softBudgets() (daily, monthly float64, err error) {
	return SoftBudgets(s.store, s.DailyBudget, s.MonthlyBudget)
}

type softBudgetDoc struct {
	Period string `json:"period"`
	// LimitUSD is the budget in force, 0 for none.
	LimitUSD float64 `json:"limit_usd"`
	// StoredUSD is the one set in the dashboard. It is not in force while
	// Flag, the command-line flag that overrides it, is set.
	StoredUSD    float64 `json:"stored_usd"`
	Flag         string  `json:"flag,omitempty"`
	SpentUSD     float64 `json:"spent_usd"`
	ProjectedUSD float64 `json:"projected_usd,omitempty"`
}

type proxyBudgetDoc struct {
	Budget budget.Budget `json:"budget"`
	// Soft and Hard are the thresholds in force, defaults applied.
	Soft     float64   `json:"soft"`
	Hard     float64   `json:"hard"`
	SpentUSD float64   `json:"spent_usd"`
	Percent  float64   `json:"percent"`
	Reset    time.Time `json:"reset"`
}

type proxyBudgetsDoc struct {
	// Configured is whether the server was started with -budgets-file.
	Configured bool   `json:"configured"`
	Path       string `json:"path,omitempty"`
	Exists     bool   `json:"exists"`
	Revision   string `json:"revision,omitempty"`
	// Error is why the file cannot be used or edited.
	Error string `json:"error,omitempty"`
	// Unknown lists fields a proxy of this version refuses.
	Unknown []string         `json:"unknown,omitempty"`
	Budgets []proxyBudgetDoc `json:"budgets"`
}

type adminBudgetsDoc struct {
	Soft  []softBudgetDoc `json:"soft"`
	Proxy proxyBudgetsDoc `json:"proxy"`
}

func (s *Server) handleAdminBudgets(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if !adminAllowed(r) {
			http.Error(w, "admin access required", http.StatusForbidden)
			return
		}
		doc, err := s.adminBudgets(r.Context())
		if err != nil {
			s.log.Error("admin budgets failed", "error", err)
			http.Error(w, "could not read the database", http.StatusInternalServerError)
			return
		}
		writeJSON(w, doc)
	case http.MethodPost:
		s.changeBudgets(w, r)
	default:
		w.Header().Set("Allow", "GET, HEAD, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) adminBudgets(ctx context.Context) (adminBudgetsDoc, error) {
	now := s.Generated()
	var doc adminBudgetsDoc
	// Measured as the alerts measure them: every developer, no filter.
	from := localDay(now).AddDate(0, 0, -31)
	days, err := s.store.Daily(ctx, store.Filter{DateFrom: &from})
	if err != nil {
		return doc, err
	}
	burn := burnWindows(days, now)
	day := softBudgetDoc{Period: store.SoftDay, LimitUSD: s.DailyBudget}
	month := softBudgetDoc{Period: store.SoftMonth, LimitUSD: s.MonthlyBudget}
	for _, b := range burn {
		switch b.Label {
		case "Today":
			day.SpentUSD = b.Cost
		case "Month to date":
			month.SpentUSD = b.Cost
		}
	}
	if fc := monthForecast(burn, now); fc.OK {
		month.ProjectedUSD = fc.Projected
	}
	for _, b := range []*softBudgetDoc{&day, &month} {
		if b.StoredUSD, err = s.store.SoftBudget(b.Period); err != nil {
			return doc, err
		}
		if b.LimitUSD > 0 {
			b.Flag = softFlags[b.Period]
		} else {
			b.LimitUSD = b.StoredUSD
		}
		doc.Soft = append(doc.Soft, *b)
	}

	doc.Proxy.Budgets = []proxyBudgetDoc{}
	if s.BudgetsFile == "" {
		return doc, nil
	}
	file, err := budget.Open(s.budgetsPath())
	doc.Proxy.Configured, doc.Proxy.Path, doc.Proxy.Exists = true, file.Path, file.Exists
	doc.Proxy.Revision, doc.Proxy.Unknown = file.Revision, file.Unknown
	if err != nil {
		doc.Proxy.Error = err.Error()
		return doc, nil
	}
	// The proxy's own engine does the counting, over this server's calls.
	engine := budget.New(budget.Options{Config: file.Config, Tags: s.Tags.Match, Now: func() time.Time { return now },
		Baseline: BudgetBaseline(s.store)})
	if err := engine.Refresh(ctx); err != nil {
		return doc, err
	}
	for i, st := range engine.Statuses() {
		b := file.Config.Budgets[i]
		doc.Proxy.Budgets = append(doc.Proxy.Budgets, proxyBudgetDoc{Budget: b, Soft: b.Soft(), Hard: b.Hard(),
			SpentUSD: st.SpentUSD, Percent: st.Percent, Reset: st.Reset})
	}
	return doc, nil
}

var softFlags = map[string]string{store.SoftDay: "-daily-budget", store.SoftMonth: "-monthly-budget"}

func (s *Server) budgetsPath() string {
	if abs, err := filepath.Abs(s.BudgetsFile); err == nil {
		return abs
	}
	return s.BudgetsFile
}

// BudgetBaseline reads the spend budgets are counted from out of a store.
func BudgetBaseline(st *store.Store) budget.BaselineFunc {
	return func(ctx context.Context, starts []time.Time) ([]budget.Row, error) {
		rows, err := st.SpendSince(ctx, starts)
		if err != nil {
			return nil, err
		}
		out := make([]budget.Row, len(rows))
		for i, r := range rows {
			out[i] = budget.Row{Attrs: budget.Attrs{Agent: r.Agent, Model: r.Model, Machine: r.Machine, Project: r.Project, Developer: r.Developer}, Since: r.Since}
		}
		return out, nil
	}
}

const budgetsChangedMessage = "the budgets were changed by someone else in the meantime; compare with the current ones, then save again"

// changeBudgets serves POST /api/admin/budgets. Every change says what it was
// based on, so two admins, or an admin and an editor, cannot undo each other
// unknowingly:
//
//	{"action":"soft","period":"day","limit_usd":20,"was_usd":0}   (0 removes)
//	{"action":"save","original":"","budget":{…},"revision":"…"}   (no original adds)
//	{"action":"delete","original":"daily cap","revision":"…"}
func (s *Server) changeBudgets(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action   string          `json:"action"`
		Period   string          `json:"period"`
		LimitUSD float64         `json:"limit_usd"`
		WasUSD   *float64        `json:"was_usd"`
		Original string          `json:"original"`
		Budget   json.RawMessage `json:"budget"`
		Revision string          `json:"revision"`
	}
	if !s.adminChange(w, r, &req) {
		return
	}
	switch req.Action {
	case "soft":
		flag, ok := softFlags[req.Period]
		if !ok || req.LimitUSD < 0 || req.WasUSD == nil {
			http.Error(w, "a period of day or month, a limit of 0 or more and the previous limit are required", http.StatusBadRequest)
			return
		}
		if req.Period == store.SoftDay && s.DailyBudget > 0 || req.Period == store.SoftMonth && s.MonthlyBudget > 0 {
			http.Error(w, "this budget is set by "+flag+" on the server's command line; change it there", http.StatusConflict)
			return
		}
		ok, err := s.store.SetSoftBudget(req.Period, *req.WasUSD, req.LimitUSD)
		if err != nil {
			s.log.Error("set soft budget failed", "error", err)
			http.Error(w, "could not save the budget", http.StatusInternalServerError)
			return
		}
		if !ok {
			http.Error(w, budgetsChangedMessage, http.StatusConflict)
			return
		}
		s.log.Info("admin changed a soft budget", "by", s.actor(r), "period", req.Period, "limit_usd", req.LimitUSD, "was_usd", *req.WasUSD)
		s.bumpGeneration()
	case "save", "delete":
		if s.BudgetsFile == "" {
			http.Error(w, "start the server with -budgets-file to edit the proxy's budgets here", http.StatusConflict)
			return
		}
		if code, msg := s.changeBudgetsFile(s.actor(r), req.Action, req.Original, req.Budget, req.Revision); code != 0 {
			http.Error(w, msg, code)
			return
		}
	default:
		http.Error(w, `action must be "soft", "save" or "delete"`, http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// changeBudgetsFile makes one change to the budgets file, and returns the
// status and message of a refusal, or 0.
func (s *Server) changeBudgetsFile(by, action, original string, raw json.RawMessage, revision string) (int, string) {
	s.budgetsFileMu.Lock()
	defer s.budgetsFileMu.Unlock()
	file, err := budget.Open(s.budgetsPath())
	if err == nil && file.Revision != revision {
		err = budget.ErrChanged
	}
	if errors.Is(err, budget.ErrChanged) {
		return http.StatusConflict, budgetsChangedMessage
	}
	if err != nil {
		return http.StatusConflict, "the budgets file has a problem to fix by hand first: " + err.Error()
	}
	name := original
	if action == "delete" {
		err = file.Delete(original)
	} else {
		var b budget.Budget
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&b); err != nil {
			return http.StatusBadRequest, "invalid budget: " + err.Error()
		}
		name = b.Name
		err = file.Put(original, b)
	}
	if errors.Is(err, budget.ErrNoBudget) {
		return http.StatusNotFound, err.Error()
	}
	if err != nil {
		return http.StatusBadRequest, err.Error()
	}
	if err := file.Save(); errors.Is(err, budget.ErrChanged) {
		return http.StatusConflict, budgetsChangedMessage
	} else if err != nil {
		s.log.Error("could not write the budgets file", "error", err)
		return http.StatusInternalServerError, "could not write the budgets file: " + err.Error()
	}
	s.log.Info("admin changed the budgets file", "by", by, "action", action, "budget", name, "was", original)
	return 0, ""
}
