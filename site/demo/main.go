// Command demo writes a dashd database of made-up usage for the website's
// screenshots: a small team, a month of sessions across agents, models,
// machines and repositories, and plan-limit readings. Nothing in it comes
// from real logs.
//
//	go run ./site/demo -db /tmp/demo.db
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
)

// price is list price per million tokens: input, output, cache read, cache write.
type price struct{ in, out, cr, cw float64 }

var prices = map[string]price{
	"claude-opus-4-6":   {5, 25, 0.5, 6.25},
	"claude-sonnet-4-5": {3, 15, 0.3, 3.75},
	"claude-haiku-4-5":  {1, 5, 0.1, 1.25},
	"gpt-5.1-codex":     {1.25, 10, 0.125, 0},
	"gpt-5-mini":        {0.25, 2, 0.025, 0},
	"gemini-3-pro":      {2, 12, 0.2, 0},
	"gemini-3-flash":    {0.5, 3, 0.05, 0},
	"qwen3-coder-30b":   {0, 0, 0, 0},
}

type dev struct {
	name, machine string
	// agents this developer uses, with relative weight.
	agents map[string]int
	repos  []string
	share  bool
}

var team = []dev{
	{"maya", "maya-mbp", map[string]int{"claude": 6, "codex": 2, "agy": 1}, []string{"checkout-api", "web-storefront", "infra"}, true},
	{"omar", "omar-xps", map[string]int{"claude": 3, "gemini": 2, "opencode": 2}, []string{"checkout-api", "mobile-app"}, true},
	{"lena", "lena-desk", map[string]int{"codex": 4, "claude": 2, "proxy": 1}, []string{"web-storefront", "data-pipeline"}, true},
	{"sam", "build-box", map[string]int{"agy": 4, "claude": 1}, []string{"data-pipeline", "infra"}, false},
}

var agentModels = map[string][]string{
	"claude":   {"claude-sonnet-4-5", "claude-sonnet-4-5", "claude-opus-4-6", "claude-haiku-4-5"},
	"codex":    {"gpt-5.1-codex", "gpt-5.1-codex", "gpt-5-mini"},
	"gemini":   {"gemini-3-pro", "gemini-3-flash"},
	"agy":      {"gemini-3-pro", "gemini-3-flash", "claude-sonnet-4-5"},
	"opencode": {"claude-sonnet-4-5", "gpt-5-mini", "gemini-3-flash"},
	"proxy":    {"qwen3-coder-30b"},
}

var titles = []string{
	"Fix flaky checkout retry test", "Add idempotency keys to payments", "Migrate session store to Redis",
	"Refactor cart pricing rules", "Investigate p99 latency on /orders", "Write runbook for failover",
	"Port image pipeline to WebP", "Bump Terraform providers", "Add feature flag for new search",
	"Review PR: inventory sync", "Explain the tax calculation module", "Speed up CI cache restore",
	"Draft ADR for event sourcing", "Clean up dead i18n strings", "Add OpenTelemetry spans",
	"Fix timezone bug in reports", "Generate API client from OpenAPI", "Reduce bundle size",
}

var tools = []string{"Read", "Edit", "Bash", "Grep", "Write", "WebFetch", "Glob", "Task"}

func main() {
	dbPath := flag.String("db", "demo.db", "database to create (must not exist)")
	flag.Parse()
	if _, err := os.Stat(*dbPath); err == nil {
		log.Fatalf("%s exists; demo writes a new database only", *dbPath)
	}
	st, err := store.Open(*dbPath)
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	r := rand.New(rand.NewPCG(7, 11))
	now := time.Now().Truncate(time.Minute)
	n := 0
	for _, d := range team {
		var pool []string
		for a, w := range d.agents {
			for range w {
				pool = append(pool, a)
			}
		}
		for day := 60; day >= 0; day-- {
			date := now.AddDate(0, 0, -day)
			if wd := date.Weekday(); (wd == time.Saturday || wd == time.Sunday) && r.IntN(4) > 0 {
				continue
			}
			for s := range 1 + r.IntN(4) {
				agent := pool[r.IntN(len(pool))]
				repo := d.repos[r.IntN(len(d.repos))]
				start := time.Date(date.Year(), date.Month(), date.Day(), 9+r.IntN(9), r.IntN(60), 0, 0, time.Local)
				if start.After(now) {
					start = now.Add(-time.Duration(30+r.IntN(120)) * time.Minute)
				}
				n++
				write(st, r, d, agent, repo, start, n, "", "")
				if agent == "claude" && r.IntN(3) == 0 {
					n++
					write(st, r, d, agent, repo, start.Add(5*time.Minute), n, fmt.Sprintf("demo-%d", n-1), []string{"Explore", "general-purpose", "code-reviewer"}[r.IntN(3)])
				}
				_ = s
			}
		}
		// Each machine has just pushed, as it would to a team server.
		if err := st.RecordMachineHeartbeat(store.Heartbeat{Machine: d.machine, SessionsPushed: 1, CallsPushed: 20,
			At: now.Add(-time.Duration(20+r.IntN(90)) * time.Second), Version: "v0.17.2"}); err != nil {
			log.Fatal(err)
		}
		if d.share {
			if err := st.SetSharing(d.name, true); err != nil {
				log.Fatal(err)
			}
		}
		var repos []model.ProjectRepo
		for _, repo := range d.repos {
			repos = append(repos, model.ProjectRepo{Project: "/home/" + d.name + "/src/" + repo, Repo: "github.com/acme/" + repo})
		}
		if err := st.SaveProjectRepos(d.machine, repos); err != nil {
			log.Fatal(err)
		}
	}
	readings := []limits.Reading{
		{Provider: limits.ProviderClaude, Window: "five_hour", Utilization: 64, ResetsAt: now.Add(2*time.Hour + 10*time.Minute), ObservedAt: now},
		{Provider: limits.ProviderClaude, Window: "seven_day", Utilization: 41, ResetsAt: now.Add(78 * time.Hour), ObservedAt: now},
		{Provider: limits.ProviderAntigravity, Window: "gemini-weekly", Utilization: 86, ResetsAt: now.Add(50 * time.Hour), ObservedAt: now},
		{Provider: limits.ProviderAntigravity, Window: "gemini-5h", Utilization: 22, ResetsAt: now.Add(3 * time.Hour), ObservedAt: now},
	}
	if err := st.SaveProviderReadings("maya-mbp", readings); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("wrote %d sessions to %s\n", n, *dbPath)
}

func write(st *store.Store, r *rand.Rand, d dev, agent, repo string, start time.Time, n int, parent, subagent string) {
	uid := fmt.Sprintf("demo-%d", n)
	project := "/home/" + d.name + "/src/" + repo
	models := agentModels[agent]
	mdl := models[r.IntN(len(models))]
	p := prices[mdl]
	calls := 8 + r.IntN(60)
	if subagent != "" {
		calls = 4 + r.IntN(15)
	}
	sess := model.SessionWrite{
		Session: model.Session{UID: uid, Agent: agent, Project: project, Machine: d.machine,
			Title: titles[r.IntN(len(titles))], ParentUID: parent, Subagent: subagent, Developer: d.name},
		Path: "/demo/" + uid,
	}
	at := start
	branch := ""
	if agent == "claude" {
		branch = fmt.Sprintf("work/%d", n/3)
	}
	ctx := 8000 + r.IntN(12000)
	for i := range calls {
		in := 200 + r.IntN(3000)
		out := 150 + r.IntN(2500)
		cr := ctx
		cw := 0
		if i == 0 || r.IntN(6) == 0 {
			cw = 2000 + r.IntN(8000)
		}
		ctx += out + r.IntN(2500)
		compacted := false
		if ctx > 160000 {
			ctx, compacted = 30000, true
		}
		secs := float64(out)/(40+r.Float64()*60) + 0.5
		cost := (float64(in)*p.in + float64(out)*p.out + float64(cr)*p.cr + float64(cw)*p.cw) / 1e6
		c := model.Call{SessionUID: uid, CallKey: fmt.Sprint(i), Agent: agent, Project: project, Machine: d.machine,
			Model: mdl, Time: at, Day: at.Format("2006-01-02"), InputTokens: in, OutputTokens: out, CacheReadTokens: cr,
			CacheWriteTokens: cw, TotalTokens: in + out + cr + cw, LLMSeconds: secs, CostUSD: cost, Priced: true,
			Subagent: subagent, ToolUses: r.IntN(4), Compacted: compacted, Branch: branch}
		sess.Calls = append(sess.Calls, c)
		for t := range c.ToolUses {
			sess.ToolCalls = append(sess.ToolCalls, model.ToolCall{SessionUID: uid, Agent: agent, Project: project,
				Machine: d.machine, Tool: tools[r.IntN(len(tools))], CallKey: fmt.Sprintf("%d-%d", i, t),
				Time: at.Add(time.Duration(secs * float64(time.Second))), Seconds: 0.2 + r.Float64()*4, IsError: r.IntN(25) == 0})
		}
		at = at.Add(time.Duration(secs*float64(time.Second)) + time.Duration(5+r.IntN(90))*time.Second)
	}
	// Two sessions in three end in a commit.
	if n%3 != 0 && subagent == "" {
		sum := sha256.Sum256([]byte(uid))
		if err := st.SaveCommits(d.machine, []model.Commit{{Project: project, Hash: hex.EncodeToString(sum[:20]), TS: at.Unix(),
			Authored: at.Unix(), Subject: sess.Title, Branch: fmt.Sprintf("work/%d", n/3), PR: n / 3, Developer: d.name}}); err != nil {
			log.Fatal(err)
		}
	}
	if err := st.ReplaceSession(sess); err != nil {
		log.Fatal(err)
	}
	// As the scanner does: a session's totals are rebuilt from its calls.
	if err := st.RecomputeSession(uid); err != nil {
		log.Fatal(err)
	}
}
