package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tonym128/dashd/internal/money"
)

func TestCurrencyFlags(t *testing.T) {
	t.Cleanup(func() { money.SetDisplay(money.USD) })
	db := filepath.Join(t.TempDir(), "d.db")
	if out, code := cli(t, "stats", "-db", db, "-currency", "eur", "-exchange-rate", "0.9"); code != 0 || !strings.Contains(out, "cost       €0.00") {
		t.Errorf("flags: %d %s", code, out)
	}
	for _, args := range [][]string{
		{"-currency", "EUR"},
		{"-exchange-rate", "0.9"},
		{"-currency", "EUR", "-exchange-rate", "lots"},
		{"-currency", "euros", "-exchange-rate", "0.9"},
	} {
		if out, code := cli(t, append([]string{"stats", "-db", db}, args...)...); code == 0 {
			t.Errorf("%q was accepted: %s", args, out)
		}
	}
	t.Setenv("DASHD_CURRENCY", "NZD")
	t.Setenv("DASHD_EXCHANGE_RATE", "1.7")
	if out, code := cli(t, "stats", "-db", db); code != 0 || !strings.Contains(out, "NZ$0.00") {
		t.Errorf("environment: %d %s", code, out)
	}
}
