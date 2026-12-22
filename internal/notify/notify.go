// Package notify delivers alerts and digests: to a chat webhook, an ntfy
// topic or by email. Each channel is independent, so a caller can use any mix
// and one that is down says nothing about the others.
//
// Errors never carry a webhook URL, a token or a password: they are logged,
// and a webhook URL is itself a secret.
package notify

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// sendTimeout bounds one delivery, so a service that accepts a connection and
// then goes quiet cannot hold up the other channels for long.
const sendTimeout = 20 * time.Second

// Severity decides how loudly a channel that can tell delivers a message.
type Severity int

const (
	Info     Severity = iota // a digest, a forecast
	Warning                  // a budget or a limit threshold was crossed
	Critical                 // work is stopping: a limit reached, a budget blocking
)

// Message is one alert or digest.
type Message struct {
	// Title is a subject line. The webhook has no place for it and ignores it.
	Title    string
	Text     string
	Severity Severity
	// Markdown marks Text as Markdown rather than plain text.
	Markdown bool
}

// Notifier is one place messages go.
type Notifier interface {
	// Name identifies the channel in logs and in the marks that keep it from
	// repeating a message, so it must not change between releases.
	Name() string
	// Send delivers m. A nil error means the service accepted it; anything
	// else means it is safe to try again.
	Send(ctx context.Context, m Message) error
}

// withoutURL drops the request URL that net/http puts in its errors.
func withoutURL(err error) error {
	var ue *url.Error
	for errors.As(err, &ue) {
		err = ue.Err
	}
	return err
}

// headerText makes s safe as a one-line header value: control characters,
// line breaks above all, become spaces, and it is cut to limit characters.
func headerText(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "\uFFFD"))
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > limit {
		s = string(r[:limit-1]) + "…"
	}
	return s
}

// truncateBytes cuts s to at most limit bytes without splitting a character.
func truncateBytes(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	const mark = "…"
	cut := limit - len(mark)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + mark
}
