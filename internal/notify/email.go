package notify

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// How the connection to the mail server is encrypted.
const (
	TLSStartTLS = "starttls" // connect in clear text, then require STARTTLS
	TLSImplicit = "tls"      // TLS from the first byte, usually port 465
	TLSNone     = "none"     // no encryption, and so no credentials
)

// EmailConfig configures NewEmail.
type EmailConfig struct {
	// Addr is the mail server, host or host:port. Without a port the TLS
	// mode's usual one is used.
	Addr string
	// TLS is one of the modes above. Empty means TLSImplicit for port 465 and
	// TLSStartTLS for any other.
	TLS                string
	Username, Password string
	// From is one address and To a comma-separated list; both may have
	// display names.
	From, To string
	Log      *slog.Logger
}

// Email sends plain-text mail through an SMTP server.
type Email struct {
	host, port         string
	tls                string
	username, password string
	from               *mail.Address
	to                 []*mail.Address
	log                *slog.Logger

	timeout time.Duration
	rootCAs *x509.CertPool // nil for the system's; tests set their own
}

// errBadServer does not quote the value: someone may have written it as a URL
// with a password in it.
var errBadServer = errors.New("email: mail server: want host or host:port")

// NewEmail checks c. A configuration that would need the password to cross
// the network in clear text is refused here, not at the first alert.
func NewEmail(c EmailConfig) (*Email, error) {
	e := &Email{tls: c.TLS, username: c.Username, password: c.Password, log: c.Log, timeout: sendTimeout}
	if e.log == nil {
		e.log = slog.Default()
	}
	if c.Addr == "" || c.From == "" || c.To == "" {
		return nil, errors.New("email: needs a mail server, a from address and at least one recipient")
	}

	var err error
	if e.host, e.port, err = net.SplitHostPort(c.Addr); err != nil {
		// No port, or something that is not an address at all.
		if e.host, e.port, err = net.SplitHostPort(c.Addr + ":0"); err != nil {
			return nil, errBadServer
		}
		e.port = map[string]string{TLSImplicit: "465", TLSNone: "25"}[c.TLS]
		if e.port == "" {
			e.port = "587"
		}
	}
	if p, err := strconv.ParseUint(e.port, 10, 16); err != nil || p == 0 || e.host == "" {
		return nil, errBadServer
	}
	switch e.tls {
	case "":
		e.tls = TLSStartTLS
		if e.port == "465" {
			e.tls = TLSImplicit
		}
	case TLSStartTLS, TLSImplicit, TLSNone:
	default:
		return nil, fmt.Errorf("email: TLS mode %q: want %s, %s or %s", e.tls, TLSStartTLS, TLSImplicit, TLSNone)
	}
	if (e.username == "") != (e.password == "") {
		return nil, errors.New("email: a user name and a password go together; only one is set")
	}
	if e.username != "" && e.tls == TLSNone {
		return nil, errors.New("email: refusing to send credentials without TLS")
	}

	from, err := parseAddresses(c.From)
	if err != nil || len(from) != 1 {
		return nil, fmt.Errorf("email: from address %q: want one address", c.From)
	}
	e.from = from[0]
	if e.to, err = parseAddresses(c.To); err != nil {
		return nil, fmt.Errorf("email: recipients %q: want comma-separated addresses", c.To)
	}
	return e, nil
}

// parseAddresses reads a comma-separated address list. Control characters are
// refused before parsing, since the parser accepts a folded line, and so are
// addresses that would need the SMTPUTF8 extension.
func parseAddresses(s string) ([]*mail.Address, error) {
	if strings.ContainsFunc(s, unicode.IsControl) {
		return nil, errors.New("control character in address")
	}
	list, err := mail.ParseAddressList(s)
	if err != nil {
		return nil, err
	}
	var out []*mail.Address
	for _, a := range list {
		if strings.ContainsFunc(a.Address, func(r rune) bool { return r > unicode.MaxASCII || unicode.IsControl(r) }) {
			return nil, errors.New("address is not ASCII")
		}
		if !slices.ContainsFunc(out, func(b *mail.Address) bool { return strings.EqualFold(a.Address, b.Address) }) {
			out = append(out, a)
		}
	}
	return out, nil
}

// Name implements Notifier.
func (*Email) Name() string { return "email" }

// Send delivers one mail to every recipient. A recipient the server refuses
// is logged and skipped: failing would mail the others again on every retry.
// It is an error only when no recipient was accepted.
func (e *Email) Send(ctx context.Context, m Message) error {
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	if err := e.send(ctx, e.compose(m, time.Now())); err != nil {
		if ctx.Err() != nil {
			// The connection was closed under the client; say why.
			err = ctx.Err()
		}
		return fmt.Errorf("email: %w", err)
	}
	return nil
}

func (e *Email) send(ctx context.Context, msg []byte) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(e.host, e.port))
	if err != nil {
		return err
	}
	defer conn.Close()
	// net/smtp knows nothing of contexts, so ending ctx closes the connection.
	raw := conn
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()

	tlsConfig := &tls.Config{ServerName: e.host, RootCAs: e.rootCAs, MinVersion: tls.VersionTLS12}
	if e.tls == TLSImplicit {
		conn = tls.Client(conn, tlsConfig)
	}
	c, err := smtp.NewClient(conn, e.host)
	if err != nil {
		return err
	}
	defer c.Close()
	// Go's default greeting is "localhost", which some relays turn away.
	if err := c.Hello(addressLiteral(raw.LocalAddr())); err != nil {
		return err
	}
	if e.tls == TLSStartTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("the mail server does not offer STARTTLS; refusing to continue without encryption")
		}
		if err := c.StartTLS(tlsConfig); err != nil {
			return fmt.Errorf("STARTTLS: %w", err)
		}
	}
	if e.username != "" {
		if err := e.authenticate(c); err != nil {
			return err
		}
	}

	if err := c.Mail(e.from.Address); err != nil {
		return fmt.Errorf("sender refused: %w", err)
	}
	accepted := 0
	var refused error
	for _, to := range e.to {
		err := c.Rcpt(to.Address)
		if err == nil {
			accepted++
			continue
		}
		var reply *textproto.Error
		if !errors.As(err, &reply) {
			return err // the connection failed, not the recipient
		}
		refused = err
		if len(e.to) > 1 {
			e.log.Warn("mail server refused a recipient", "recipient", to.Address, "error", err)
		}
	}
	if accepted == 0 {
		return fmt.Errorf("every recipient refused: %w", refused)
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	// The server has the mail. A failed goodbye must not have it sent again.
	_ = c.Quit()
	return nil
}

// authenticate signs in with PLAIN or, for servers without it such as
// Microsoft's, LOGIN. Only the reply code of a refusal is reported: the text
// is the server's and could repeat what it was sent.
func (e *Email) authenticate(c *smtp.Client) error {
	if _, ok := c.TLSConnectionState(); !ok {
		return errors.New("refusing to send credentials without TLS")
	}
	_, offered := c.Extension("AUTH")
	mechanisms := strings.Fields(strings.ToUpper(offered))
	var auth smtp.Auth
	switch {
	case slices.Contains(mechanisms, "PLAIN"):
		auth = smtp.PlainAuth("", e.username, e.password, e.host)
	case slices.Contains(mechanisms, "LOGIN"):
		auth = &loginAuth{username: e.username, password: e.password}
	default:
		return errors.New("the mail server offers neither PLAIN nor LOGIN authentication")
	}
	err := c.Auth(auth)
	var reply *textproto.Error
	if errors.As(err, &reply) {
		return fmt.Errorf("sign-in refused with code %d; check the user name and password", reply.Code)
	}
	return err
}

// loginAuth is the LOGIN mechanism, which net/smtp leaves out.
type loginAuth struct {
	username, password string
	step               int
}

func (a *loginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS {
		return "", nil, errors.New("refusing to send credentials without TLS")
	}
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(_ []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.step++
	switch a.step {
	case 1:
		return []byte(a.username), nil
	case 2:
		return []byte(a.password), nil
	}
	return nil, errors.New("unexpected LOGIN prompt")
}

// addressLiteral names this end of a connection by its address, which RFC
// 5321 allows a client that has no host name of its own to do.
func addressLiteral(a net.Addr) string {
	t, ok := a.(*net.TCPAddr)
	if !ok {
		return "localhost"
	}
	if v4 := t.IP.To4(); v4 != nil {
		return "[" + v4.String() + "]"
	}
	return "[IPv6:" + t.IP.String() + "]"
}

// compose builds the mail. Every header value is either parsed and
// re-encoded (the addresses), cleaned of line breaks (the subject) or
// generated here, so no text from a project or budget name can add a header.
func (e *Email) compose(m Message, now time.Time) []byte {
	to := make([]string, len(e.to))
	for i, a := range e.to {
		to[i] = a.String()
	}
	domain := e.from.Address[strings.LastIndexByte(e.from.Address, '@')+1:]
	subject := mime.QEncoding.Encode("utf-8", headerText(m.Title, 150))

	var b bytes.Buffer
	for _, h := range [][2]string{
		{"From", e.from.String()},
		// One per line, so a long list stays within the line limit; the same
		// goes for the words of an encoded subject.
		{"To", strings.Join(to, ",\r\n ")},
		{"Subject", strings.ReplaceAll(subject, "?= =?", "?=\r\n =?")},
		{"Date", now.Format(time.RFC1123Z)},
		{"Message-ID", "<" + rand.Text() + "@" + domain + ">"},
		{"Auto-Submitted", "auto-generated"},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=utf-8"},
		{"Content-Transfer-Encoding", "quoted-printable"},
	} {
		b.WriteString(h[0] + ": " + h[1] + "\r\n")
	}
	b.WriteString("\r\n")
	// Writes to a bytes.Buffer do not fail.
	qp := quotedprintable.NewWriter(&b)
	_, _ = qp.Write([]byte(strings.TrimRight(m.Text, "\n") + "\n"))
	_ = qp.Close()
	return b.Bytes()
}
