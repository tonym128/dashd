package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// Webhook posts to a chat service's incoming webhook.
type Webhook struct {
	URL string
	// Client defaults to one with a timeout.
	Client *http.Client
}

// Name implements Notifier.
func (Webhook) Name() string { return "webhook" }

// Send posts the text as JSON with both "text" (Slack, Mattermost, Google
// Chat) and "content" (Discord) set, which covers the common chat webhooks
// without per-service configuration.
func (w Webhook) Send(ctx context.Context, m Message) error {
	if w.URL == "" {
		return fmt.Errorf("no webhook URL configured")
	}
	client := w.Client
	if client == nil {
		client = &http.Client{Timeout: sendTimeout}
	}
	content := m.Text
	if len(content) > 1900 {
		content = content[:1900] + "…"
	}
	body, _ := json.Marshal(map[string]string{"text": m.Text, "content": content})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(body))
	if err != nil {
		// The parser's own error quotes the part it could not read.
		return errors.New("webhook: the URL is not valid")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "dashd")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("webhook: %w", withoutURL(err))
	}
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook: status %d", resp.StatusCode)
	}
	return nil
}
