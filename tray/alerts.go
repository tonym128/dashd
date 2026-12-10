package main

import "fmt"

// notifyFunc is notify, replaceable in tests.
var notifyFunc = notify

// alerter decides when a status is worth a desktop notification: when the
// level rises to amber or red, once per rise. Going back to green re-arms
// it; an unreadable server changes nothing.
type alerter struct{ shown Level }

func (a *alerter) check(s Status) (title, body string, ok bool) {
	l := s.Level()
	switch {
	case l == LevelUnknown:
		return "", "", false
	case l == LevelOK:
		a.shown = LevelOK
		return "", "", false
	case l <= a.shown:
		return "", "", false
	}
	a.shown = l
	title = "dashd: plan limit at " + fmt.Sprintf("%.0f%%", s.Percent)
	if l == LevelOver {
		title = "dashd: plan limit reached"
	}
	body = s.Limit
	if body == "" {
		body = fmt.Sprintf("%.0f%% used", s.Percent)
	}
	return title, body, true
}
