// Package plans compares recorded usage at pay-per-token prices with
// subscription fees, and says which would have been cheapest.
//
// A fee is a published fact and lives in plans.json, dated and with the page
// it was read from. What a plan allows mostly is not: providers rarely publish
// it in tokens. So nothing here holds an allowance. Whether usage would have
// fitted in a plan is worked out only from the user's own evidence (a limit
// they configured, or the provider's reading of their account), scaled by a
// multiple the provider publishes; without that, the answer is "unknown".
package plans

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

//go:embed plans.json
var embedded []byte

// Plan is one subscription a provider sells to a person.
type Plan struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Name     string `json:"name"`
	// MonthlyUSD is the price billed monthly, in US dollars before tax.
	MonthlyUSD float64 `json:"monthly_usd"`
	// Agents are the programs whose usage the plan covers.
	Agents []string `json:"agents"`
	// Aliases are other names a user may have given the plan.
	Aliases []string `json:"aliases,omitempty"`
	// Multiples are the provider's published usage multiples per limit window
	// ("five_hour", "seven_day"), all relative to the same plan of that
	// provider. Left out where the provider publishes none.
	Multiples map[string]float64 `json:"multiples,omitempty"`
	Note      string             `json:"note,omitempty"`
	// Source is the page the price was read from, on the day Checked.
	Source  string `json:"source,omitempty"`
	Checked string `json:"checked,omitempty"`
	// Remove, in a user's file, drops the built-in plan with this id.
	Remove bool `json:"remove,omitempty"`
	// User marks a price that came from the user's file.
	User bool `json:"-"`
}

// Catalogue is the table of plans.
type Catalogue struct {
	Plans []Plan
}

// Default is the built-in table.
func Default() Catalogue {
	ps, err := decode(embedded)
	if err != nil {
		panic("plans.json: " + err.Error()) // embedded, and covered by a test
	}
	return Catalogue{Plans: ps}
}

// Load is the built-in table with a user's file applied. An empty path means
// no file.
func Load(path string) (Catalogue, error) {
	c := Default()
	if path == "" {
		return c, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Catalogue{}, fmt.Errorf("plans file: %w", err)
	}
	user, err := decode(raw)
	if err != nil {
		return Catalogue{}, fmt.Errorf("plans file: %w", err)
	}
	if c, err = c.with(user); err != nil {
		return Catalogue{}, fmt.Errorf("plans file: %w", err)
	}
	return c, nil
}

func decode(raw []byte) ([]Plan, error) {
	var doc struct {
		Plans []Plan `json:"plans"`
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	return doc.Plans, nil
}

// with applies a user's entries: one with a known id changes the fields it
// gives (or removes the plan), any other adds a plan.
func (c Catalogue) with(user []Plan) (Catalogue, error) {
	out := Catalogue{Plans: slices.Clone(c.Plans)}
	for _, u := range user {
		if u.ID == "" {
			return c, fmt.Errorf("a plan has no id")
		}
		i := slices.IndexFunc(out.Plans, func(p Plan) bool { return p.ID == u.ID })
		switch {
		case u.Remove && i < 0:
			return c, fmt.Errorf("cannot remove %q: no such plan", u.ID)
		case u.Remove:
			out.Plans = slices.Delete(out.Plans, i, i+1)
		case i < 0:
			u.User = true
			out.Plans = append(out.Plans, u)
		default:
			out.Plans[i] = merge(out.Plans[i], u)
		}
	}
	return out, out.validate()
}

func merge(p, u Plan) Plan {
	if u.MonthlyUSD != 0 {
		// The page and date vouch for the built-in price, not this one.
		p.MonthlyUSD, p.Source, p.Checked, p.User = u.MonthlyUSD, "", "", true
	}
	if u.Provider != "" {
		p.Provider = u.Provider
	}
	if u.Name != "" {
		p.Name = u.Name
	}
	if u.Agents != nil {
		p.Agents = u.Agents
	}
	if u.Aliases != nil {
		p.Aliases = u.Aliases
	}
	if u.Multiples != nil {
		p.Multiples = maps.Clone(u.Multiples)
	}
	if u.Note != "" {
		p.Note = u.Note
	}
	if u.Source != "" {
		p.Source = u.Source
	}
	if u.Checked != "" {
		p.Checked = u.Checked
	}
	return p
}

func (c Catalogue) validate() error {
	ids := map[string]bool{}
	provider := map[string]string{}
	for _, p := range c.Plans {
		if ids[p.ID] {
			return fmt.Errorf("plan %q appears twice", p.ID)
		}
		ids[p.ID] = true
		if p.Provider == "" || p.Name == "" || len(p.Agents) == 0 || p.MonthlyUSD <= 0 {
			return fmt.Errorf("plan %q needs a provider, a name, agents and a monthly_usd above 0", p.ID)
		}
		for _, a := range p.Agents {
			if other, ok := provider[a]; ok && other != p.Provider {
				return fmt.Errorf("agent %q is covered by plans of both %s and %s", a, other, p.Provider)
			}
			provider[a] = p.Provider
		}
		for w, m := range p.Multiples {
			if (w != fiveHour && w != sevenDay) || m <= 0 {
				return fmt.Errorf("plan %q has multiple %q: %v; use five_hour or seven_day, above 0", p.ID, w, m)
			}
		}
		if p.Source != "" {
			if u, err := url.Parse(p.Source); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				return fmt.Errorf("plan %q has source %q; use a web address", p.ID, p.Source)
			}
		}
		if p.Checked != "" {
			if _, err := time.Parse(time.DateOnly, p.Checked); err != nil {
				return fmt.Errorf("plan %q has checked %q; use YYYY-MM-DD", p.ID, p.Checked)
			}
		}
	}
	return nil
}

// match finds a provider's plan by a name the user gave it. A name that fits
// no entry exactly finds nothing: "Max 20x" is not "Max".
func (c Catalogue) match(provider, name string) *Plan {
	want := normalName(name)
	if want == "" {
		return nil
	}
	for i, p := range c.Plans {
		if p.Provider != provider {
			continue
		}
		for _, n := range append([]string{p.ID, p.Name}, p.Aliases...) {
			if normalName(n) == want {
				return &c.Plans[i]
			}
		}
	}
	return nil
}

// normalName keeps letters, digits and the + that tells Pro+ from Pro.
func normalName(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '+':
			return r
		}
		return -1
	}, strings.ToLower(s))
}
