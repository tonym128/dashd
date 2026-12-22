package money

import (
	"math"
	"testing"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		code string
		rate float64
		want Currency
	}{
		{"", 0, USD},
		{"usd", 0, USD},
		{"USD", 1, USD},
		{" aud ", 1.52, Currency{Code: "AUD", Symbol: "A$", Rate: 1.52}},
		{"CHF", 0.8, Currency{Code: "CHF", Symbol: "CHF ", Rate: 0.8}},
		{"JPY", 150, Currency{Code: "JPY", Symbol: "¥", Rate: 150, NoCents: true}},
	} {
		if got, err := Parse(tc.code, tc.rate); err != nil || got != tc.want {
			t.Errorf("Parse(%q, %v) = %+v, %v", tc.code, tc.rate, got, err)
		}
	}
	for _, tc := range []struct {
		code string
		rate float64
	}{{"AUD", 0}, {"AUD", -1}, {"AUD", math.NaN()}, {"AUD", math.Inf(1)}, {"", 1.5}, {"USD", 2}, {"dollars", 1}, {"A$", 1}, {"<b>", 1}} {
		if got, err := Parse(tc.code, tc.rate); err == nil {
			t.Errorf("Parse(%q, %v) = %+v, want an error", tc.code, tc.rate, got)
		}
	}
}

func TestText(t *testing.T) {
	aud := Currency{Symbol: "A$", Rate: 1.5}
	yen := Currency{Symbol: "¥", Rate: 150, NoCents: true}
	chf := Currency{Symbol: "CHF ", Rate: 1}
	for _, tc := range []struct {
		c      Currency
		usd    float64
		digits int
		want   string
	}{
		{USD, 0, 2, "$0.00"},
		{USD, 1234567.891, 2, "$1,234,567.89"},
		{USD, -1500, 2, "-$1,500.00"},
		{USD, -0.001, 2, "$0.00"},
		{USD, 999.996, 2, "$1,000.00"},
		{USD, 12345, 0, "$12,345"},
		{USD, 0.0042, 4, "$0.0042"},
		{aud, 1000, 2, "A$1,500.00"},
		{yen, 1000, 2, "¥150,000"},
		{yen, 0.01, 4, "¥1.50"},
		{chf, 1234.5, 2, "CHF 1,234.50"},
	} {
		if got := tc.c.Grouped(tc.usd, tc.digits); got != tc.want {
			t.Errorf("Grouped(%v, %d) in %q = %q, want %q", tc.usd, tc.digits, tc.c.Symbol, got, tc.want)
		}
	}
	if got := USD.Text(1234.5, 2); got != "$1234.50" {
		t.Errorf("Text = %q", got)
	}
}

func TestDecimal(t *testing.T) {
	for v, want := range map[float64]string{0: "0.0", 12.34: "12.3", 1234.56: "1,234.6", -1234.56: "-1,234.6"} {
		if got := Decimal(v, 1); got != want {
			t.Errorf("Decimal(%v) = %q, want %q", v, got, want)
		}
	}
}

func TestCount(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", -1000: "-1,000", -999: "-999", 1234567: "1,234,567"} {
		if got := Count(n); got != want {
			t.Errorf("Count(%d) = %q, want %q", n, got, want)
		}
	}
}
