package web

import (
	"encoding/json"
	"fmt"
	"html/template"

	"github.com/tonym128/dashd/internal/money"
)

// Funcs are the template helpers.
var Funcs = template.FuncMap{
	// count writes a whole number with thousands separators.
	"count": func(v any) (string, error) {
		switch n := v.(type) {
		case int:
			return money.Count(n), nil
		case int64:
			return money.Count(n), nil
		}
		return "", fmt.Errorf("count: %T is not a whole number", v)
	},
	// currency is what the page's scripts show amounts in, nil for US dollars.
	"currency": shownCurrency,
	// jsonList emits a []string as a JavaScript array, safely. The values are
	// model names, project paths and agent ids taken from session logs, so they
	// are untrusted: encoding them rather than pasting them keeps a project path
	// containing a quote from breaking the script.
	"jsonList": func(v []string) template.JS {
		if v == nil {
			return template.JS("[]")
		}
		b, err := json.Marshal(v)
		if err != nil {
			return template.JS("[]")
		}
		return template.JS(b)
	},
	// compactInt shortens a token count: 182400 -> "182.4k". The int form
	// serves a context window, which is stored as an int.
	"compactInt": func(v any) string {
		switch n := v.(type) {
		case int64:
			return formatCompact(n)
		case int:
			return formatCompact(int64(n))
		}
		return ""
	},
}
