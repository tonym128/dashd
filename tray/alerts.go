package main

import "fmt"

// notifyFunc is notify, replaceable in tests.
var notifyFunc = notify

// alerter decides when a limit window is worth a desktop notification: when
// it rises to amber (80%) or red (100%), once per rise. A window that drops
// back below 80% re-arms; an unreadable server changes nothing.
type alerter struct{ shown map[string]Level }

type alert struct{ title, body string }

func (a *alerter) check(s Status) []alert {
	if s.Err != nil {
		return nil
	}
	if a.shown == nil {
		a.shown = map[string]Level{}
	}
	var out []alert
	for _, l := range s.Limits {
		lv := l.level()
		if lv <= a.shown[l.Name] {
			if lv == LevelOK {
				a.shown[l.Name] = LevelOK
			}
			continue
		}
		a.shown[l.Name] = lv
		if lv == LevelOK {
			continue
		}
		title := fmt.Sprintf("dashd: %s at %.0f%%", l.Name, l.Percent)
		if lv == LevelOver {
			title = "dashd: " + l.Name + " limit reached"
		}
		out = append(out, alert{title, l.text(s.At)})
	}
	return out
}
