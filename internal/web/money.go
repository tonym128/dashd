package web

import "github.com/tonym128/dashd/internal/money"

// shownCurrency is the display currency, or nil when it is US dollars, which
// readers of the page and the API assume.
func shownCurrency() *money.Currency {
	if c := money.Display(); c != money.USD {
		return &c
	}
	return nil
}

// usd writes a US dollar amount in the display currency.
func usd(v float64) string { return money.Grouped(v, 2) }
