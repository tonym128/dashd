package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/tonym128/dashd/internal/plans"
)

// planAdvice compares the filtered usage with subscription fees. The filter
// has been through guardDeveloperFilter, and the answer names no developer.
func (s *Server) planAdvice(ctx context.Context, q url.Values, months int) (plans.Advice, error) {
	filter, _, err := parseFilter(q)
	if err != nil {
		return plans.Advice{}, err
	}
	s.applyTagFilter(ctx, &filter, q)
	return plans.Advise(ctx, s.store, plans.Inputs{Filter: filter, Months: months, Limits: s.Limits,
		Catalogue: s.PlanCatalogue, Now: s.Generated()})
}

// handlePlanAdviceAPI serves GET /api/plan-advice?months=3: what the last
// whole months would have cost per token, on the user's subscription and on
// the provider's other plans.
func (s *Server) handlePlanAdviceAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	months := plans.DefaultMonths
	if raw := q.Get("months"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > plans.MaxMonths {
			http.Error(w, fmt.Sprintf("months must be an integer between 1 and %d", plans.MaxMonths), http.StatusBadRequest)
			return
		}
		months = n
	}
	if _, _, err := parseFilter(q); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	adv, err := s.planAdvice(r.Context(), q, months)
	if err != nil {
		s.log.Error("plan advice failed", "error", err)
		http.Error(w, "could not compare plans", http.StatusInternalServerError)
		return
	}
	writeJSON(w, adv)
}
