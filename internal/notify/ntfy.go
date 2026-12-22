package notify

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"unicode"
)

// ntfyMaxBytes is ntfy's message limit; a longer body is turned into an
// attachment, which many servers refuse.
const ntfyMaxBytes = 4096

// Ntfy publishes to an ntfy topic.
type Ntfy struct {
	topicURL string
	token    string
	client   *http.Client
}

// NewNtfy checks a topic URL, such as https://ntfy.sh/my-topic, and an
// optional access token.
func NewNtfy(topicURL, token string) (*Ntfy, error) {
	u, err := url.Parse(topicURL)
	if err != nil {
		// The parser's own error quotes the part it could not read.
		return nil, errors.New("ntfy URL: is not a valid URL")
	}
	switch {
	case (u.Scheme != "https" && u.Scheme != "http") || u.Host == "":
		return nil, errors.New("ntfy URL: want a topic URL such as https://ntfy.sh/my-topic")
	case u.User != nil:
		return nil, errors.New("ntfy URL: must not contain a user name or password; use an access token")
	case u.RawQuery != "" || u.Fragment != "":
		return nil, errors.New("ntfy URL: must not have a query; dashd sets the title, priority and tags itself")
	case strings.Trim(u.Path, "/") == "":
		return nil, errors.New("ntfy URL: has no topic; want one such as https://ntfy.sh/my-topic")
	}
	if strings.ContainsFunc(token, func(r rune) bool { return r > unicode.MaxASCII || unicode.IsControl(r) || r == ' ' }) {
		return nil, errors.New("ntfy token: must be a single token without spaces or line breaks")
	}
	return &Ntfy{
		topicURL: strings.TrimRight(u.String(), "/"),
		token:    token,
		client: &http.Client{
			Timeout: sendTimeout,
			// Following a redirect turns the POST into a GET, which would
			// look like a delivery and publish nothing.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// Name implements Notifier.
func (*Ntfy) Name() string { return "ntfy" }

// Send implements Notifier.
func (n *Ntfy) Send(ctx context.Context, m Message) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.topicURL, strings.NewReader(truncateBytes(m.Text, ntfyMaxBytes)))
	if err != nil {
		return errors.New("ntfy: the URL is not valid")
	}
	priority, tags := "default", "bar_chart"
	switch m.Severity {
	case Warning:
		priority, tags = "high", "warning"
	case Critical:
		priority, tags = "urgent", "rotating_light"
	}
	req.Header.Set("Title", mime.QEncoding.Encode("utf-8", headerText(m.Title, 150)))
	req.Header.Set("Priority", priority)
	req.Header.Set("Tags", tags)
	if m.Markdown {
		req.Header.Set("Markdown", "yes")
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	req.Header.Set("User-Agent", "dashd")
	if n.token != "" {
		req.Header.Set("Authorization", "Bearer "+n.token)
	}
	resp, err := n.client.Do(req)
	if err != nil {
		return fmt.Errorf("ntfy: %w", withoutURL(err))
	}
	resp.Body.Close()
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return fmt.Errorf("ntfy: status %d: the topic URL redirects; use the address it redirects to", resp.StatusCode)
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("ntfy: status %d: check the access token and its permission to publish to the topic", resp.StatusCode)
	}
	return fmt.Errorf("ntfy: status %d", resp.StatusCode)
}
