// Package smtptest is a small SMTP server on the loopback address for tests.
// It accepts mail, delivers nothing and records what it was sent.
package smtptest

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"testing"
)

// Mail is one accepted message.
type Mail struct {
	From string
	To   []string
	Data string // with CRLF line endings, dot-unstuffed
}

// Config says how the server behaves.
type Config struct {
	Implicit bool     // TLS from the first byte
	StartTLS bool     // offer STARTTLS
	Auth     []string // mechanisms to offer, encrypted or not
	Username string
	Password string
	Refuse   []string // recipients to refuse with 550
	Silent   bool     // accept connections and never say anything
	HangUp   bool     // drop the connection once a message is accepted
}

// Server is a running fake.
type Server struct {
	Addr  string
	Roots *x509.CertPool // trusts the server's certificate

	cfg  Config
	tls  *tls.Config
	mu   sync.Mutex
	mail []Mail
	seen []string
}

// New starts a server that stops when the test ends.
func New(t testing.TB, cfg Config) *Server {
	t.Helper()
	// httptest already carries a certificate for 127.0.0.1.
	h := httptest.NewTLSServer(http.NotFoundHandler())
	cert, leaf := h.TLS.Certificates[0], h.Certificate()
	h.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Addr: ln.Addr().String(), Roots: x509.NewCertPool(), cfg: cfg,
		tls: &tls.Config{Certificates: []tls.Certificate{cert}}}
	s.Roots.AddCert(leaf)

	var wg sync.WaitGroup
	var mu sync.Mutex
	var open []net.Conn
	wg.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			open = append(open, conn)
			mu.Unlock()
			wg.Go(func() {
				defer conn.Close()
				s.serve(conn)
			})
		}
	})
	t.Cleanup(func() {
		ln.Close()
		mu.Lock()
		for _, c := range open {
			c.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
	return s
}

// Mail returns the messages accepted so far.
func (s *Server) Mail() []Mail {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.mail)
}

// Seen returns every line clients sent outside message bodies.
func (s *Server) Seen() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.seen, "\n")
}

func (s *Server) serve(conn net.Conn) {
	if s.cfg.Silent {
		_, _ = io.Copy(io.Discard, conn)
		return
	}
	if s.cfg.Implicit {
		conn = tls.Server(conn, s.tls)
	}
	r := textproto.NewReader(bufio.NewReader(conn))
	say := func(format string, a ...any) { fmt.Fprintf(conn, format+"\r\n", a...) }
	read := func() (string, bool) {
		line, err := r.ReadLine()
		if err == nil {
			s.mu.Lock()
			s.seen = append(s.seen, line)
			s.mu.Unlock()
		}
		return line, err == nil
	}
	secret := func(text string) string {
		say("334 %s", base64.StdEncoding.EncodeToString([]byte(text)))
		line, _ := read()
		b, _ := base64.StdEncoding.DecodeString(line)
		return string(b)
	}

	encrypted := s.cfg.Implicit
	var m Mail
	say("220 smtptest")
	for {
		line, ok := read()
		if !ok {
			return
		}
		verb, arg, _ := strings.Cut(line, " ")
		switch strings.ToUpper(verb) {
		case "EHLO":
			ext := []string{"smtptest"}
			if s.cfg.StartTLS && !encrypted {
				ext = append(ext, "STARTTLS")
			}
			if len(s.cfg.Auth) > 0 {
				ext = append(ext, "AUTH "+strings.Join(s.cfg.Auth, " "))
			}
			for i, e := range ext {
				sep := "-"
				if i == len(ext)-1 {
					sep = " "
				}
				say("250%s%s", sep, e)
			}
		case "STARTTLS":
			say("220 go ahead")
			conn = tls.Server(conn, s.tls)
			r = textproto.NewReader(bufio.NewReader(conn))
			encrypted = true
		case "AUTH":
			var user, pass string
			mech, initial, _ := strings.Cut(arg, " ")
			if mech == "PLAIN" {
				b, _ := base64.StdEncoding.DecodeString(initial)
				if parts := strings.Split(string(b), "\x00"); len(parts) == 3 {
					user, pass = parts[1], parts[2]
				}
			} else {
				user, pass = secret("Username:"), secret("Password:")
			}
			if user != s.cfg.Username || pass != s.cfg.Password {
				// Repeating the credentials is what a client must not log.
				say("535 no such login %s %s", user, pass)
				continue
			}
			say("235 welcome")
		case "MAIL":
			m = Mail{From: address(arg)}
			say("250 ok")
		case "RCPT":
			if to := address(arg); slices.Contains(s.cfg.Refuse, to) {
				say("550 no such user")
			} else {
				m.To = append(m.To, to)
				say("250 ok")
			}
		case "DATA":
			say("354 go on")
			body, err := r.ReadDotLines()
			if err != nil {
				return
			}
			m.Data = strings.Join(body, "\r\n") + "\r\n"
			s.mu.Lock()
			s.mail = append(s.mail, m)
			s.mu.Unlock()
			say("250 accepted")
			if s.cfg.HangUp {
				return
			}
		case "QUIT":
			say("221 bye")
			return
		default:
			say("500 what")
		}
	}
}

// address takes a@b from "FROM:<a@b> BODY=8BITMIME".
func address(arg string) string {
	_, rest, _ := strings.Cut(arg, "<")
	addr, _, _ := strings.Cut(rest, ">")
	return addr
}
