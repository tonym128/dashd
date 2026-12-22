package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"time"

	"github.com/tonym128/dashd/internal/budget"
	"github.com/tonym128/dashd/internal/notify"
	"github.com/tonym128/dashd/internal/store"
	"github.com/tonym128/dashd/internal/web"
)

// budgetRefreshEvery is how often the ledger re-reads stored spend, so
// scanned agents and other proxies count toward a budget too.
const budgetRefreshEvery = 30 * time.Second

// budgetReloadEvery is how often the proxy looks for changes to its budgets
// file, whether made in the dashboard's Admin view or by hand.
const budgetReloadEvery = 10 * time.Second

// newBudgetEngine builds the proxy's budget engine. With a local store the
// ledger starts from stored spend and is refreshed from it; with a remote
// server it counts the proxy's own calls and keeps them in a state file, so
// a restart does not reset a spent budget. With a budgets file it runs even
// when the file lists none yet, because one may be added while it runs.
func newBudgetEngine(ctx context.Context, o options, st *store.Store, cfg budget.Config, log *slog.Logger) (*budget.Engine, error) {
	if len(cfg.Budgets) == 0 && o.budgetsFile == "" {
		return budget.New(budget.Options{}), nil
	}
	tags, err := web.LoadTags(o.tagsFile)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(o.db)
	if st == nil {
		dir = filepath.Dir(o.stateDB)
	}
	channels, err := notifiers(o, log)
	if err != nil {
		return nil, err
	}
	opts := budget.Options{
		Config: cfg,
		Tags:   tags.Match,
		Events: budgetEventSink(filepath.Join(dir, "budget-events.jsonl"), channels, log),
	}
	if st != nil {
		opts.Baseline = web.BudgetBaseline(st)
	} else {
		opts.StatePath = filepath.Join(dir, "proxy-budgets.json")
	}
	e := budget.New(opts)
	if st != nil {
		if err := e.Refresh(ctx); err != nil {
			log.Warn("budget baseline failed; counting from zero until the next refresh", "error", err)
		}
		go func() {
			t := time.NewTicker(budgetRefreshEvery)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					if err := e.Refresh(ctx); err != nil && ctx.Err() == nil {
						log.Warn("budget refresh failed", "error", err)
					}
				}
			}
		}()
	}
	if o.budgetsFile != "" {
		reload := budgetReloader(o.budgetsFile, cfg, e, log)
		go func() {
			t := time.NewTicker(budgetReloadEvery)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					reload(ctx)
				}
			}
		}()
	}
	return e, nil
}

// budgetReloader returns a function that applies the budgets file to the
// engine if it has changed since the last call. A file that cannot be read or
// is not valid leaves the budgets in force as they are: a typo must not lift a
// block.
func budgetReloader(path string, cfg budget.Config, e *budget.Engine, log *slog.Logger) func(context.Context) {
	problem := ""
	return func(ctx context.Context) {
		next, err := budget.Load(path)
		if err != nil {
			if err.Error() != problem {
				problem = err.Error()
				log.Warn("budgets file not reloaded; the previous budgets stay in force", "error", err)
			}
			return
		}
		problem = ""
		if reflect.DeepEqual(next, cfg) {
			return
		}
		cfg = next
		e.SetConfig(next)
		if err := e.Refresh(ctx); err != nil && ctx.Err() == nil {
			log.Warn("budget refresh failed", "error", err)
		}
		log.Info("budgets file reloaded", "budgets", len(next.Budgets))
	}
}

// budgetEventSink logs an event, appends it to the events file and sends it
// to each configured channel. That happens in the background, so a slow chat
// service or mail server never holds up a proxied request or another channel.
func budgetEventSink(path string, channels []notify.Notifier, log *slog.Logger) func(budget.Event) {
	var mu sync.Mutex
	return func(ev budget.Event) {
		log.Warn("budget event", "budget", ev.Budget, "kind", ev.Kind, "spent_usd", ev.SpentUSD,
			"limit_usd", ev.LimitUSD, "by", ev.By, "reason", ev.Reason, "message", ev.Message)
		if raw, err := json.Marshal(ev); err == nil {
			mu.Lock()
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
				if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
					_, _ = f.Write(append(raw, '\n'))
					_ = f.Close()
				}
			}
			mu.Unlock()
		}
		msg := budgetMessage(ev)
		for _, n := range channels {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				if err := n.Send(ctx, msg); err != nil {
					log.Warn("budget alert failed", "channel", n.Name(), "error", err)
				}
			}()
		}
	}
}

// budgetMessage words a budget event for the channels.
func budgetMessage(ev budget.Event) notify.Message {
	m := notify.Message{Title: fmt.Sprintf("dashd: budget %q", ev.Budget), Text: "dashd: " + ev.Message, Severity: notify.Warning}
	switch ev.Kind {
	case budget.EventSoft:
		m.Title += fmt.Sprintf(" is at %.0f%%", ev.Percent)
	case budget.EventHard:
		m.Title += " is over its limit"
	case budget.EventBlocked:
		m.Title += " is blocking requests"
		m.Severity = notify.Critical
	case budget.EventThrottled:
		m.Title += " is slowing requests"
	default:
		m.Severity = notify.Info
	}
	return m
}

// scopeText describes what a budget covers.
func scopeText(s budget.Status) string {
	if s.Scope == budget.ScopeAll {
		return "all spend"
	}
	return s.Scope + " " + s.Match
}
