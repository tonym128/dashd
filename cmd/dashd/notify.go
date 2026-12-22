package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/tonym128/dashd/internal/notify"
	"github.com/tonym128/dashd/internal/web"
)

// notifyEnv fills the ntfy and email options not given as flags from the
// environment. Their secrets are read by resolveSecrets.
func notifyEnv(o *options) {
	for _, v := range []struct {
		val *string
		env string
	}{
		{&o.ntfyURL, "DASHD_NTFY_URL"},
		{&o.emailTo, "DASHD_EMAIL_TO"},
		{&o.emailFrom, "DASHD_EMAIL_FROM"},
		{&o.smtpServer, "DASHD_SMTP_SERVER"},
		{&o.smtpTLS, "DASHD_SMTP_TLS"},
		{&o.smtpUsername, "DASHD_SMTP_USERNAME"},
	} {
		if *v.val == "" {
			*v.val = os.Getenv(v.env)
		}
	}
}

// notifiers builds the channels alerts and digests go to, none if none is
// configured. A half-configured one is an error: found out at startup, not
// when an alert fails to arrive.
func notifiers(o options, log *slog.Logger) ([]notify.Notifier, error) {
	var out []notify.Notifier
	if o.webhookURL != "" {
		out = append(out, notify.Webhook{URL: o.webhookURL})
	}
	switch {
	case o.ntfyURL != "":
		n, err := notify.NewNtfy(o.ntfyURL, o.ntfyToken)
		if err != nil {
			return nil, fmt.Errorf("-ntfy-url: %w", err)
		}
		if o.ntfyToken != "" && clearText(o.ntfyURL) {
			log.Warn("publishing to ntfy over plain HTTP: the token and every alert are sent unencrypted",
				"fix", "use an https address for -ntfy-url")
		}
		out = append(out, n)
	case o.ntfyToken != "":
		return nil, errors.New("an ntfy token is set without -ntfy-url")
	}
	if o.emailTo+o.emailFrom+o.smtpServer+o.smtpTLS+o.smtpUsername+o.smtpPassword != "" {
		if o.emailTo == "" || o.emailFrom == "" || o.smtpServer == "" {
			return nil, errors.New("email needs all of -email-to, -email-from and -smtp-server")
		}
		n, err := notify.NewEmail(notify.EmailConfig{Addr: o.smtpServer, TLS: o.smtpTLS,
			Username: o.smtpUsername, Password: o.smtpPassword, From: o.emailFrom, To: o.emailTo, Log: log})
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

// deliverDigest sends a digest to every configured channel, or prints it when
// there is none. One failing does not stop the rest, and the error says which
// already have it, since running the command again would send it twice.
func deliverDigest(ctx context.Context, o options, md string, out io.Writer) error {
	channels, err := notifiers(o, slog.Default())
	if err != nil {
		return err
	}
	if len(channels) == 0 {
		_, err := io.WriteString(out, md)
		return err
	}
	var sent []string
	var errs []error
	for _, n := range channels {
		if err := n.Send(ctx, web.DigestMessage(md)); err != nil {
			errs = append(errs, err)
			continue
		}
		sent = append(sent, n.Name())
	}
	if len(errs) > 0 && len(sent) > 0 {
		errs = append(errs, fmt.Errorf("the digest was still sent by: %s", strings.Join(sent, ", ")))
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	fmt.Fprintln(out, "digest sent")
	return nil
}
