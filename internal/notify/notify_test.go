package notify

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/quotedprintable"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/smtp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/tonym128/dashd/internal/notify/smtptest"
)

const secret = "s3cret-value"

func TestWebhookPayloadIsUnchanged(t *testing.T) {
	var body, contentType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body, contentType = string(b), r.Header.Get("Content-Type")
	}))
	defer srv.Close()
	send := func(text string) string {
		t.Helper()
		m := Message{Title: "ignored", Text: text, Severity: Critical, Markdown: true}
		if err := (Webhook{URL: srv.URL}).Send(context.Background(), m); err != nil {
			t.Fatal(err)
		}
		return body
	}
	// What receivers are built against, byte for byte.
	want := `{"content":"⚠️ dashd: a \u003cb\u003e \u0026 $1.\n","text":"⚠️ dashd: a \u003cb\u003e \u0026 $1.\n"}`
	if got := send("⚠️ dashd: a <b> & $1.\n"); got != want || contentType != "application/json" {
		t.Errorf("payload %s (%s)\nwant    %s", got, contentType, want)
	}
	long := strings.Repeat("x", 3000)
	if got, want := send(long), `{"content":"`+long[:1900]+`…","text":"`+long+`"}`; got != want {
		t.Errorf("long payload is %d bytes, want %d", len(got), len(want))
	}
}

func TestNtfyRequest(t *testing.T) {
	var got *http.Request
	var body string
	status := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, body = r, string(b)
		if status == 302 {
			w.Header().Set("Location", "/elsewhere")
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	n, err := NewNtfy(srv.URL+"/alerts/", secret)
	if err != nil {
		t.Fatal(err)
	}
	priorities := map[string]bool{}
	for _, sev := range []Severity{Info, Warning, Critical} {
		m := Message{Title: "dashd: naïve\r\nX-Evil: 1", Text: "héllo", Severity: sev, Markdown: sev == Info}
		if err := n.Send(context.Background(), m); err != nil {
			t.Fatal(err)
		}
		title, err := new(mime.WordDecoder).DecodeHeader(got.Header.Get("Title"))
		if err != nil || title != "dashd: naïve X-Evil: 1" || got.Header.Get("X-Evil") != "" {
			t.Errorf("title %q %v", title, err)
		}
		if got.Method != "POST" || got.URL.Path != "/alerts" || body != "héllo" || got.Header.Get("Authorization") != "Bearer "+secret {
			t.Errorf("%s %s %q %v", got.Method, got.URL, body, got.Header)
		}
		if (got.Header.Get("Markdown") == "yes") != m.Markdown || got.Header.Get("Tags") == "" {
			t.Errorf("severity %d headers %v", sev, got.Header)
		}
		priorities[got.Header.Get("Priority")] = true
	}
	if len(priorities) != 3 {
		t.Errorf("severities share a priority: %v", priorities)
	}

	// Over the limit ntfy would make an attachment of it.
	if err := n.Send(context.Background(), Message{Text: strings.Repeat("é", 4000)}); err != nil {
		t.Fatal(err)
	}
	if len(body) > ntfyMaxBytes || len(body) < ntfyMaxBytes-4 || !utf8.ValidString(body) {
		t.Errorf("long body: %d bytes, valid %v", len(body), utf8.ValidString(body))
	}

	// A redirect would publish nothing, so it is not a delivery.
	for _, status = range []int{302, 401, 429, 500} {
		if err := n.Send(context.Background(), Message{Text: "x"}); err == nil {
			t.Errorf("status %d counted as sent", status)
		}
	}

	open, _ := NewNtfy(srv.URL+"/open", "")
	status = 200
	if err := open.Send(context.Background(), Message{Text: "x"}); err != nil || got.Header.Get("Authorization") != "" {
		t.Errorf("open topic: %v, authorization %q", err, got.Header.Get("Authorization"))
	}
}

func TestNtfyConfig(t *testing.T) {
	for _, u := range []string{"", "ntfy.sh/topic", "ftp://ntfy.sh/topic", "https://ntfy.sh", "https://ntfy.sh/",
		"https://u:" + secret + "@ntfy.sh/t", "https://ntfy.sh/t?auth=" + secret, "https://ntfy.sh:" + secret + "/t"} {
		if _, err := NewNtfy(u, ""); err == nil {
			t.Errorf("accepted %q", u)
		} else if strings.Contains(err.Error(), secret) {
			t.Errorf("the error repeats the secret: %v", err)
		}
	}
	if _, err := NewNtfy("https://ntfy.sh/t", secret+"\nX: 1"); err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("token with a line break: %v", err)
	}
}

func TestHTTPErrorsHideTheURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	base := srv.URL
	srv.Close()
	n, err := NewNtfy(base+"/"+secret, secret)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []Notifier{Webhook{URL: base + "/" + secret}, Webhook{URL: "http://h:" + secret + "/"}, n} {
		err := c.Send(context.Background(), Message{Text: "x"})
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Errorf("%s: %v", c.Name(), err)
		}
	}
}

func newEmail(t *testing.T, srv *smtptest.Server, c EmailConfig) *Email {
	t.Helper()
	c.Addr = srv.Addr
	if c.From == "" {
		c.From = "dashd <dashd@example.com>"
	}
	if c.To == "" {
		c.To = "a@example.com"
	}
	e, err := NewEmail(c)
	if err != nil {
		t.Fatal(err)
	}
	e.rootCAs = srv.Roots
	return e
}

func TestEmailSignsInOverTLS(t *testing.T) {
	for name, tc := range map[string]struct {
		srv  smtptest.Config
		mode string
	}{
		"starttls plain": {smtptest.Config{StartTLS: true, Auth: []string{"LOGIN", "PLAIN"}}, TLSStartTLS},
		"starttls login": {smtptest.Config{StartTLS: true, Auth: []string{"LOGIN"}}, TLSStartTLS},
		"implicit plain": {smtptest.Config{Implicit: true, Auth: []string{"PLAIN"}}, TLSImplicit},
	} {
		t.Run(name, func(t *testing.T) {
			tc.srv.Username, tc.srv.Password = "me", secret
			srv := smtptest.New(t, tc.srv)
			e := newEmail(t, srv, EmailConfig{TLS: tc.mode, Username: "me", Password: secret, To: "a@example.com, Bé <b@example.com>, A@example.com"})
			if err := e.Send(context.Background(), Message{Title: "hi", Text: "body"}); err != nil {
				t.Fatal(err)
			}
			got := srv.Mail()
			if len(got) != 1 || got[0].From != "dashd@example.com" || strings.Join(got[0].To, " ") != "a@example.com b@example.com" {
				t.Fatalf("%+v", got)
			}

			e.password = "wrong-" + secret
			err := e.Send(context.Background(), Message{Text: "x"})
			if err == nil || !strings.Contains(err.Error(), "535") || strings.Contains(err.Error(), secret) {
				t.Errorf("bad password: %v", err)
			}
			if len(srv.Mail()) != 1 {
				t.Error("mail sent without signing in")
			}
		})
	}
}

func TestEmailNeverFallsBackToClearText(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte("\x00me\x00" + secret))
	check := func(srv *smtptest.Server, e *Email) {
		t.Helper()
		if err := e.Send(context.Background(), Message{Text: "private"}); err == nil {
			t.Error("sent")
		}
		if seen := srv.Seen(); strings.Contains(seen, "AUTH") || strings.Contains(seen, encoded) || strings.Contains(seen, "MAIL") {
			t.Errorf("client went on in clear text:\n%s", seen)
		}
	}
	// A server, or someone in between, that hides STARTTLS.
	srv := smtptest.New(t, smtptest.Config{Auth: []string{"PLAIN", "LOGIN"}, Username: "me", Password: secret})
	check(srv, newEmail(t, srv, EmailConfig{Username: "me", Password: secret}))
	check(srv, newEmail(t, srv, EmailConfig{}))
	// Even if the configuration check were bypassed.
	e := newEmail(t, srv, EmailConfig{TLS: TLSNone})
	e.username, e.password = "me", secret
	check(srv, e)
	// A certificate nobody vouches for.
	srv = smtptest.New(t, smtptest.Config{StartTLS: true, Auth: []string{"PLAIN"}, Username: "me", Password: secret})
	e = newEmail(t, srv, EmailConfig{Username: "me", Password: secret})
	e.rootCAs = nil
	check(srv, e)

	if _, _, err := (&loginAuth{}).Start(&smtp.ServerInfo{Name: "localhost"}); err == nil {
		t.Error("LOGIN started without TLS")
	}
}

func TestEmailMessage(t *testing.T) {
	srv := smtptest.New(t, smtptest.Config{})
	var many []string
	for i := range 60 {
		many = append(many, fmt.Sprintf("Somebody With A Long Name <user%d@example.com>", i))
	}
	e := newEmail(t, srv, EmailConfig{TLS: TLSNone, From: `"Dàshd, Inc" <dashd@example.com>`, To: strings.Join(many, ", ")})
	text := "## Digest – ⚠️\n.\n..dots\nBcc: evil@example.com\n" + strings.Repeat("long ", 400) + "\nend"
	title := "budget “x”\r\nBcc: evil@example.com\r\n\r\n" + strings.Repeat("é", 200)
	if err := e.Send(context.Background(), Message{Title: title, Text: text}); err != nil {
		t.Fatal(err)
	}
	got := srv.Mail()
	if len(got) != 1 || len(got[0].To) != 60 {
		t.Fatalf("%d mails", len(got))
	}
	for _, line := range strings.Split(got[0].Data, "\r\n") {
		if len(line) > 998 || strings.ContainsFunc(line, func(r rune) bool { return r > 126 }) {
			t.Errorf("line not fit for mail (%d bytes): %.80q", len(line), line)
		}
	}
	m, err := mail.ReadMessage(strings.NewReader(got[0].Data))
	if err != nil {
		t.Fatal(err)
	}
	if m.Header.Get("Bcc") != "" || len(m.Header["Subject"]) != 1 {
		t.Errorf("injected header: %v", m.Header)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
	if err != nil || !strings.HasPrefix(subject, "budget “x” Bcc: evil@example.com é") || !strings.HasSuffix(subject, "é…") {
		t.Errorf("subject %q %v", subject, err)
	}
	if from, err := m.Header.AddressList("From"); err != nil || from[0].Name != "Dàshd, Inc" {
		t.Errorf("from %v %v", from, err)
	}
	if to, err := m.Header.AddressList("To"); err != nil || len(to) != 60 {
		t.Errorf("to: %d %v", len(to), err)
	}
	if _, err := m.Header.Date(); err != nil {
		t.Error(err)
	}
	if id := m.Header.Get("Message-ID"); !strings.HasSuffix(id, "@example.com>") {
		t.Errorf("message id %q", id)
	}
	body, err := io.ReadAll(quotedprintable.NewReader(m.Body))
	if err != nil || strings.ReplaceAll(string(body), "\r\n", "\n") != text+"\n" {
		t.Errorf("body %v\n%q\nwant\n%q", err, body, text)
	}
}

func TestEmailRecipientsAndRetries(t *testing.T) {
	var logged bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logged, nil))
	// One bad address must not have the others mailed again on every retry,
	// and neither must a connection lost after the server took the mail.
	srv := smtptest.New(t, smtptest.Config{Refuse: []string{"gone@example.com"}, HangUp: true})
	e := newEmail(t, srv, EmailConfig{TLS: TLSNone, To: "gone@example.com, a@example.com", Log: log})
	if err := e.Send(context.Background(), Message{Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if got := srv.Mail(); len(got) != 1 || len(got[0].To) != 1 || !strings.Contains(logged.String(), "gone@example.com") {
		t.Errorf("%+v, log %s", got, &logged)
	}
	e = newEmail(t, srv, EmailConfig{TLS: TLSNone, To: "gone@example.com"})
	if err := e.Send(context.Background(), Message{Text: "x"}); err == nil {
		t.Error("nobody accepted, yet it counted as sent")
	}
}

func TestEmailGivesUpOnASilentServer(t *testing.T) {
	for _, mode := range []string{TLSNone, TLSImplicit} {
		e := newEmail(t, smtptest.New(t, smtptest.Config{Silent: true}), EmailConfig{TLS: mode})
		e.timeout = 50 * time.Millisecond
		start := time.Now()
		err := e.Send(context.Background(), Message{Text: "x"})
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
			t.Errorf("%s: %v after %s", mode, err, time.Since(start))
		}
	}
}

func TestEmailConfig(t *testing.T) {
	ok := EmailConfig{Addr: "mail.example.com", From: "d@example.com", To: "a@example.com"}
	for name, tc := range map[string]struct {
		change    func(*EmailConfig)
		port, tls string // empty port: refused
	}{
		"default":           {func(*EmailConfig) {}, "587", TLSStartTLS},
		"465 means tls":     {func(c *EmailConfig) { c.Addr += ":465" }, "465", TLSImplicit},
		"explicit wins":     {func(c *EmailConfig) { c.Addr += ":465"; c.TLS = TLSStartTLS }, "465", TLSStartTLS},
		"tls port":          {func(c *EmailConfig) { c.TLS = TLSImplicit }, "465", TLSImplicit},
		"none port":         {func(c *EmailConfig) { c.TLS = TLSNone }, "25", TLSNone},
		"ipv6":              {func(c *EmailConfig) { c.Addr = "[::1]" }, "587", TLSStartTLS},
		"url":               {func(c *EmailConfig) { c.Addr = "smtp://me:" + secret + "@mail.example.com:587" }, "", ""},
		"bad port":          {func(c *EmailConfig) { c.Addr += ":smtp" }, "", ""},
		"no host":           {func(c *EmailConfig) { c.Addr = ":587" }, "", ""},
		"bad mode":          {func(c *EmailConfig) { c.TLS = "ssl" }, "", ""},
		"password, no TLS":  {func(c *EmailConfig) { c.TLS = TLSNone; c.Username = "me"; c.Password = secret }, "", ""},
		"password, no user": {func(c *EmailConfig) { c.Password = secret }, "", ""},
		"user, no password": {func(c *EmailConfig) { c.Username = "me" }, "", ""},
		"no recipient":      {func(c *EmailConfig) { c.To = "" }, "", ""},
		"bad recipient":     {func(c *EmailConfig) { c.To = "a@example.com, nope" }, "", ""},
		"injected":          {func(c *EmailConfig) { c.To = "a@example.com,\r\n b@example.com" }, "", ""},
		"not ASCII":         {func(c *EmailConfig) { c.To = "é@example.com" }, "", ""},
		"two senders":       {func(c *EmailConfig) { c.From = "a@example.com, b@example.com" }, "", ""},
	} {
		c := ok
		tc.change(&c)
		e, err := NewEmail(c)
		if tc.port == "" {
			if err == nil || strings.Contains(err.Error(), secret) {
				t.Errorf("%s: %v", name, err)
			}
		} else if err != nil || e.port != tc.port || e.tls != tc.tls {
			t.Errorf("%s: %+v %v", name, e, err)
		}
	}
}
