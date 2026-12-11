package limits

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func uses(ts ...string) []Use {
	out := make([]Use, len(ts))
	for i, s := range ts {
		out[i] = Use{Time: at(s), Tokens: 1000, Cost: 1}
	}
	return out
}

var acct = Account{Name: "max", Plan: "Claude Max 20x", Agents: []string{"claude"}}

func block(limitTokens int64) Window {
	return Window{Name: "5-hour", Kind: KindBlock, Hours: 5, LimitTokens: limitTokens}
}

func TestBlockStartsAtTheHourOfTheFirstCall(t *testing.T) {
	u := uses("2026-12-10T10:15:00Z", "2026-12-10T11:00:00Z", "2026-12-10T14:20:00Z")
	st := Compute(acct, block(10000), u, at("2026-12-10T14:30:00Z"))
	if !st.Active || !st.Start.Equal(at("2026-12-10T10:00:00Z")) || !st.Reset.Equal(at("2026-12-10T15:00:00Z")) {
		t.Fatalf("block = %+v", st)
	}
	if st.Calls != 3 || st.Tokens != 3000 || st.Cost != 3 {
		t.Fatalf("usage = %d calls %d tokens $%v", st.Calls, st.Tokens, st.Cost)
	}
	if st.Percent == nil || *st.Percent != 30 || st.Over {
		t.Fatalf("percent = %v over=%v", st.Percent, st.Over)
	}
}

func TestBlockChainsAndGaps(t *testing.T) {
	// The 15:30 call falls after the first block ended, so it starts a new one
	// at 15:00; the earlier calls are not in it.
	st := Compute(acct, block(0), uses("2026-12-10T10:15:00Z", "2026-12-10T14:59:00Z", "2026-12-10T15:30:00Z"), at("2026-12-10T16:00:00Z"))
	if !st.Start.Equal(at("2026-12-10T15:00:00Z")) || st.Calls != 1 {
		t.Fatalf("chained block = %+v", st)
	}
	if st.Percent != nil {
		t.Fatal("no limit set, but a percentage was reported")
	}
	// A quiet stretch longer than the block starts a fresh chain.
	st = Compute(acct, block(0), uses("2026-12-10T01:10:00Z", "2026-12-10T09:40:00Z"), at("2026-12-10T10:00:00Z"))
	if !st.Start.Equal(at("2026-12-10T09:00:00Z")) || st.Calls != 1 {
		t.Fatalf("after a gap = %+v", st)
	}
}

func TestBlockInactiveWhenLastBlockEnded(t *testing.T) {
	st := Compute(acct, block(1000), uses("2026-12-10T01:00:00Z"), at("2026-12-10T08:00:00Z"))
	if st.Active || !st.Reset.IsZero() || st.Calls != 0 || st.LimitAt != nil {
		t.Fatalf("expired block = %+v", st)
	}
	if st := Compute(acct, block(1000), nil, at("2026-12-10T08:00:00Z")); st.Active {
		t.Fatal("no calls, but a block is active")
	}
}

func TestBlockSpansMidnight(t *testing.T) {
	u := uses("2026-12-10T22:05:00Z", "2026-12-10T23:50:00Z", "2026-12-11T00:30:00Z", "2026-12-11T02:10:00Z")
	st := Compute(acct, block(0), u, at("2026-12-11T02:30:00Z"))
	if !st.Start.Equal(at("2026-12-10T22:00:00Z")) || !st.Reset.Equal(at("2026-12-11T03:00:00Z")) || st.Calls != 4 {
		t.Fatalf("midnight block = %+v", st)
	}
}

func TestTimeZonesDoNotChangeTheAnswer(t *testing.T) {
	// The same instants, written in three zones (one with a half-hour
	// offset), measure the same window.
	base := uses("2026-12-10T22:05:00Z", "2026-12-11T00:30:00Z")
	now := at("2026-12-11T01:00:00Z")
	want := Compute(acct, block(0), base, now)
	for _, name := range []string{"America/New_York", "Asia/Kolkata", "Pacific/Auckland"} {
		loc, err := time.LoadLocation(name)
		if err != nil {
			t.Skipf("no tzdata: %v", err)
		}
		in := make([]Use, len(base))
		for i, u := range base {
			in[i] = Use{Time: u.Time.In(loc), Tokens: u.Tokens, Cost: u.Cost}
		}
		got := Compute(acct, block(0), in, now.In(loc))
		if !got.Start.Equal(want.Start) || !got.Reset.Equal(want.Reset) || got.Calls != want.Calls {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
}

func TestFixedWindowRepeatsFromItsAnchor(t *testing.T) {
	w := Window{Name: "weekly", Kind: KindFixed, Hours: 168, Anchor: at("2026-12-07T09:00:00Z"), LimitUSD: 100}
	u := uses("2026-12-07T08:59:00Z", "2026-12-08T12:00:00Z", "2026-12-09T12:00:00Z")
	st := Compute(acct, w, u, at("2026-12-10T12:00:00Z"))
	if !st.Start.Equal(at("2026-12-07T09:00:00Z")) || !st.Reset.Equal(at("2026-12-14T09:00:00Z")) || st.Calls != 2 {
		t.Fatalf("weekly = %+v", st)
	}
	// Before the anchor, the period is found by stepping back.
	st = Compute(acct, w, nil, at("2026-12-01T00:00:00Z"))
	if !st.Start.Equal(at("2026-11-30T09:00:00Z")) || !st.Active {
		t.Fatalf("before anchor = %+v", st)
	}
	// Exactly on a boundary, the new period has begun.
	st = Compute(acct, w, nil, at("2026-12-14T09:00:00Z"))
	if !st.Start.Equal(at("2026-12-14T09:00:00Z")) {
		t.Fatalf("on boundary = %+v", st)
	}
}

func TestRollingWindowResetsWhenOldestCallDropsOut(t *testing.T) {
	w := Window{Name: "day", Kind: KindRolling, Hours: 24}
	st := Compute(acct, w, uses("2026-12-09T08:00:00Z", "2026-12-09T13:00:00Z", "2026-12-10T09:00:00Z"), at("2026-12-10T12:00:00Z"))
	if st.Calls != 2 || !st.Reset.Equal(at("2026-12-10T13:00:00Z")) {
		t.Fatalf("rolling = %+v", st)
	}
	if st := Compute(acct, w, nil, at("2026-12-10T12:00:00Z")); !st.Reset.IsZero() || !st.Active {
		t.Fatalf("empty rolling = %+v", st)
	}
}

func TestPaceAndProjection(t *testing.T) {
	// 4 calls of 1000 tokens across 2 hours = 33.3 tokens/min; 6000 tokens
	// left reach the limit 3h later, after the 15:00 reset.
	u := uses("2026-12-10T10:00:00Z", "2026-12-10T10:40:00Z", "2026-12-10T11:20:00Z", "2026-12-10T12:00:00Z")
	st := Compute(acct, block(10000), u, at("2026-12-10T12:00:00Z"))
	if st.TokensPerMinute < 33 || st.TokensPerMinute > 34 || st.CostPerHour != 2 {
		t.Fatalf("pace = %v tok/min $%v/h", st.TokensPerMinute, st.CostPerHour)
	}
	if st.LimitAt != nil {
		t.Fatalf("limit projected at %v, after the reset", st.LimitAt)
	}
	// With a 5000-token limit the 1000 left takes 30 minutes.
	st = Compute(acct, block(5000), u, at("2026-12-10T12:00:00Z"))
	if st.LimitAt == nil || !st.LimitAt.Equal(at("2026-12-10T12:30:00Z")) {
		t.Fatalf("limit at = %v", st.LimitAt)
	}
	// A dollar limit that is tighter wins the projection and the percentage.
	w := block(1_000_000)
	w.LimitUSD = 5
	st = Compute(acct, w, u, at("2026-12-10T12:00:00Z"))
	if st.Percent == nil || *st.Percent != 80 || st.LimitAt == nil || !st.LimitAt.Equal(at("2026-12-10T12:30:00Z")) {
		t.Fatalf("usd limit = %v at %v", st.Percent, st.LimitAt)
	}
	// Over the limit: no projection.
	st = Compute(acct, block(3000), u, at("2026-12-10T12:00:00Z"))
	if !st.Over || st.LimitAt != nil {
		t.Fatalf("over = %+v", st)
	}
	// A call made this very second is paced over a minute, not divided by 0.
	st = Compute(acct, block(0), uses("2026-12-10T12:00:00Z"), at("2026-12-10T12:00:00Z"))
	if st.TokensPerMinute != 1000 {
		t.Fatalf("first-call pace = %v", st.TokensPerMinute)
	}
}

func TestFutureCallsIgnored(t *testing.T) {
	st := Compute(acct, block(0), uses("2026-12-10T10:00:00Z", "2026-12-10T13:00:00Z"), at("2026-12-10T11:00:00Z"))
	if st.Calls != 1 {
		t.Fatalf("calls = %d", st.Calls)
	}
}

func TestLookback(t *testing.T) {
	now := at("2026-12-10T12:00:00Z")
	a := Account{Windows: []Window{block(0), {Kind: KindRolling, Hours: 24}}}
	if got := a.Lookback(now); !got.Equal(now.Add(-29 * time.Hour)) {
		t.Fatalf("block lookback = %v", got)
	}
	a.Windows = append(a.Windows, Window{Kind: KindFixed, Hours: 168, Anchor: at("2026-12-07T09:00:00Z")})
	if got := a.Lookback(now); !got.Equal(at("2026-12-07T09:00:00Z")) {
		t.Fatalf("fixed lookback = %v", got)
	}
}

func TestAttachPicksNewestMatchingReading(t *testing.T) {
	a := Account{Name: "max", Provider: ProviderClaude, Machines: []string{"laptop", "desk"}}
	w := Window{Name: "5-hour", ProviderWindow: "five_hour"}
	rs := []Reading{
		{Provider: ProviderClaude, Window: "five_hour", Machine: "laptop", Utilization: 10, ObservedAt: at("2026-12-10T10:00:00Z")},
		{Provider: ProviderClaude, Window: "five_hour", Machine: "desk", Utilization: 20, ObservedAt: at("2026-12-10T11:00:00Z")},
		{Provider: ProviderClaude, Window: "five_hour", Machine: "other", Utilization: 90, ObservedAt: at("2026-12-10T12:00:00Z")},
		{Provider: ProviderClaude, Window: "seven_day", Machine: "desk", Utilization: 50, ObservedAt: at("2026-12-10T12:00:00Z")},
		{Provider: "openai", Window: "five_hour", Machine: "desk", Utilization: 70, ObservedAt: at("2026-12-10T12:00:00Z")},
	}
	var st Status
	Attach(a, w, &st, rs)
	if st.Provider == nil || st.Provider.Utilization != 20 {
		t.Fatalf("attached = %+v", st.Provider)
	}
	// No provider configured: nothing attached.
	st = Status{}
	Attach(Account{}, w, &st, rs)
	if st.Provider != nil {
		t.Fatal("attached without a provider")
	}
}

func TestParseValidates(t *testing.T) {
	good := `{"accounts":[{"name":"max","plan":"Claude Max 20x","agents":["claude"],"provider":"claude",
	  "windows":[{"name":"5-hour","kind":"block","hours":5,"limit_tokens":1000000,"provider_window":"five_hour"},
	             {"name":"weekly","kind":"fixed","hours":168,"anchor":"2026-12-07T09:00:00Z","limit_usd":500}]}]}`
	c, err := Parse([]byte(good))
	if err != nil || len(c.Accounts) != 1 || len(c.Accounts[0].Windows) != 2 || c.Accounts[0].Windows[1].Anchor.IsZero() {
		t.Fatalf("good config = %+v %v", c, err)
	}
	bad := map[string]string{
		"no name":         `{"accounts":[{"agents":["claude"],"windows":[{"name":"w","kind":"block","hours":5}]}]}`,
		"duplicate":       `{"accounts":[{"name":"a","agents":["c"],"windows":[{"name":"w","kind":"block","hours":5}]},{"name":"a","agents":["c"],"windows":[{"name":"w","kind":"block","hours":5}]}]}`,
		"no agents":       `{"accounts":[{"name":"a","windows":[{"name":"w","kind":"block","hours":5}]}]}`,
		"no windows":      `{"accounts":[{"name":"a","agents":["c"]}]}`,
		"window name":     `{"accounts":[{"name":"a","agents":["c"],"windows":[{"kind":"block","hours":5}]}]}`,
		"dup window":      `{"accounts":[{"name":"a","agents":["c"],"windows":[{"name":"w","kind":"block","hours":5},{"name":"w","kind":"rolling","hours":5}]}]}`,
		"hours":           `{"accounts":[{"name":"a","agents":["c"],"windows":[{"name":"w","kind":"block","hours":0}]}]}`,
		"negative":        `{"accounts":[{"name":"a","agents":["c"],"windows":[{"name":"w","kind":"block","hours":5,"limit_usd":-1}]}]}`,
		"fixed no anchor": `{"accounts":[{"name":"a","agents":["c"],"windows":[{"name":"w","kind":"fixed","hours":5}]}]}`,
		"kind":            `{"accounts":[{"name":"a","agents":["c"],"windows":[{"name":"w","kind":"daily","hours":5}]}]}`,
		"unknown field":   `{"accounts":[{"name":"a","agents":["c"],"limit":5,"windows":[{"name":"w","kind":"block","hours":5}]}]}`,
		"not json":        `{`,
	}
	for name, raw := range bad {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestLoad(t *testing.T) {
	if c, err := Load(""); err != nil || len(c.Accounts) != 0 {
		t.Fatalf("empty path = %+v %v", c, err)
	}
	if _, err := Load(t.TempDir() + "/missing.json"); err == nil || !strings.Contains(err.Error(), "limits file") {
		t.Fatalf("missing file = %v", err)
	}
}

func TestValidateModels(t *testing.T) {
	base := `{"accounts":[{"name":"a","agents":["agy"],"models":[%s],"windows":[{"name":"w","kind":"rolling","hours":5}]}]}`
	for m, ok := range map[string]bool{`"gemini-*"`: true, `"claude-opus-5.5"`: true, `"*"`: false, `"gem*ini*"`: false, `""`: false} {
		_, err := Parse([]byte(fmt.Sprintf(base, m)))
		if (err == nil) != ok {
			t.Errorf("models %s: err = %v", m, err)
		}
	}
}
