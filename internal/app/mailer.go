package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Mail is one outgoing message.
type Mail struct {
	To, Subject, HTML, Text string
}

// Mailer sends email. Tests use a fake; production uses the Resend API.
type Mailer interface {
	Send(ctx context.Context, m Mail) error
}

const resendURL = "https://api.resend.com/emails"

// ResendMailer sends mail through the Resend HTTP API.
type ResendMailer struct {
	apiKey string
	from   string
	url    string // overridable in tests
	client *http.Client
}

// NewResendMailer returns nil when the key or sender is empty, which means
// guest sharing is disabled. The key comes from RESEND_API_KEY and the sender from TERMIYOU_MAIL_FROM.
func NewResendMailer(apiKey, from string) *ResendMailer {
	apiKey, from = strings.TrimSpace(apiKey), strings.TrimSpace(from)
	if apiKey == "" || from == "" {
		return nil
	}
	return &ResendMailer{apiKey: apiKey, from: from, url: resendURL, client: &http.Client{Timeout: 15 * time.Second}}
}

func (m *ResendMailer) Send(ctx context.Context, mail Mail) error {
	body, err := json.Marshal(map[string]any{
		"from":    m.from,
		"to":      []string{mail.To},
		"subject": mail.Subject,
		"html":    mail.HTML,
		"text":    mail.Text,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+m.apiKey)
	req.Header.Set("Content-Type", "application/json")
	res, err := m.client.Do(req)
	if err != nil {
		// The URL error text never contains request headers, so the key is not exposed.
		return fmt.Errorf("resend request failed: %w", err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if res.StatusCode < 200 || res.StatusCode > 299 {
		// Resend errors carry a "message" field (for example an unverified
		// sender domain). It is redacted below in case a server echoes the key.
		var e struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Message != "" {
			// A server may echo the credential back; never pass it on.
			msg := e.Message
			if m.apiKey != "" {
				msg = strings.ReplaceAll(msg, m.apiKey, "[redacted]")
			}
			if len(msg) > 300 {
				msg = msg[:300]
			}
			return fmt.Errorf("resend returned HTTP %d: %s", res.StatusCode, msg)
		}
		return fmt.Errorf("resend returned HTTP %d", res.StatusCode)
	}
	return nil
}
