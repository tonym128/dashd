// Package money writes amounts, and the counts beside them, for people to read. dashd stores, compares and
// exports US dollars, which is what providers charge in; a display currency
// only changes how an amount is written, at one fixed rate.
package money

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
)

// Currency is what amounts are written in.
type Currency struct {
	Code   string `json:"code"`
	Symbol string `json:"symbol"`
	// Rate is how many of it one US dollar buys.
	Rate float64 `json:"rate"`
	// NoCents marks a currency with no smaller unit, such as the yen.
	NoCents bool `json:"no_cents,omitempty"`
}

// USD is the default.
var USD = Currency{Code: "USD", Symbol: "$", Rate: 1}

// symbols are the ones that cannot be taken for US dollars or for each other.
// Any other currency is written with its code.
var symbols = map[string]string{
	"USD": "$", "AUD": "A$", "BRL": "R$", "CAD": "C$", "CNY": "CN¥", "EUR": "€", "GBP": "£", "HKD": "HK$",
	"ILS": "₪", "INR": "₹", "JPY": "¥", "KRW": "₩", "MXN": "MX$", "NZD": "NZ$", "PHP": "₱", "SGD": "S$",
	"TWD": "NT$", "UAH": "₴", "VND": "₫",
}

var noCents = []string{"CLP", "ISK", "JPY", "KRW", "PYG", "UGX", "VND", "XAF", "XOF"}

// Parse checks a currency code and rate. An empty code is US dollars.
func Parse(code string, rate float64) (Currency, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" || code == "USD" {
		if rate != 0 && rate != 1 {
			return USD, fmt.Errorf("an exchange rate needs a currency other than USD")
		}
		return USD, nil
	}
	if len(code) != 3 || strings.Trim(code, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
		return USD, fmt.Errorf("%q is not a three-letter currency code such as AUD or EUR", code)
	}
	if !(rate > 0) || math.IsInf(rate, 0) {
		return USD, fmt.Errorf("%s needs an exchange rate: how many %s one US dollar buys", code, code)
	}
	c := Currency{Code: code, Symbol: symbols[code], Rate: rate, NoCents: slices.Contains(noCents, code)}
	if c.Symbol == "" {
		c.Symbol = code + " "
	}
	return c, nil
}

// display is the process's currency. Like time.Local it is set once at
// startup, because every sentence and table has to agree on it.
var display atomic.Pointer[Currency]

// SetDisplay sets the currency Text and Grouped write.
func SetDisplay(c Currency) { display.Store(&c) }

// Display is the currency amounts are written in.
func Display() Currency {
	if c := display.Load(); c != nil {
		return *c
	}
	return USD
}

// Convert turns US dollars into c.
func (c Currency) Convert(usd float64) float64 { return usd * c.Rate }

// Text writes US dollars in c with that many decimals.
func (c Currency) Text(usd float64, digits int) string {
	if c.NoCents {
		digits = max(0, digits-2)
	}
	s := strconv.FormatFloat(math.Abs(c.Convert(usd)), 'f', digits, 64)
	if usd < 0 && strings.Trim(s, "0.") != "" {
		return "-" + c.Symbol + s
	}
	return c.Symbol + s
}

// Grouped is Text with thousands separators.
func (c Currency) Grouped(usd float64, digits int) string {
	s := c.Text(usd, digits)
	start := strings.IndexAny(s, "0123456789")
	end := len(s)
	if dot := strings.IndexByte(s[start:], '.'); dot >= 0 {
		end = start + dot
	}
	return separate(s, start, end)
}

// Text writes US dollars in the display currency.
func Text(usd float64, digits int) string { return Display().Text(usd, digits) }

// Grouped is Text with thousands separators.
func Grouped(usd float64, digits int) string { return Display().Grouped(usd, digits) }

// Count writes a whole number with thousands separators.
func Count[T ~int | ~int64](n T) string {
	s := strconv.FormatInt(int64(n), 10)
	start := 0
	if n < 0 {
		start = 1
	}
	return separate(s, start, len(s))
}

// Decimal writes a plain number with that many decimals and thousands
// separators.
func Decimal(v float64, digits int) string { return Currency{Rate: 1}.Grouped(v, digits) }

// separate puts a comma between each three digits of s[start:end].
func separate(s string, start, end int) string {
	for i := end - 3; i > start; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
