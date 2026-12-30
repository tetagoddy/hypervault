package notify

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hypervault-nas/hypervault/internal/config"
)

// Event represents an operational notification emitted by HyperVault.
type Event struct {
	Type      string         `json:"type"`
	Title     string         `json:"title"`
	Message   string         `json:"message"`
	AccountID string         `json:"accountId,omitempty"`
	Device    string         `json:"device,omitempty"`
	Timestamp string         `json:"timestamp"`
	Extra     map[string]any `json:"extra,omitempty"`
}

var httpClient = &http.Client{Timeout: 8 * time.Second}

// Send delivers an Event according to the configured Webhook preset.
func Send(cfg config.WebhookConfig, ev Event) error {
	target := strings.TrimSpace(cfg.URL)
	if target == "" {
		return errors.New("webhook URL is empty")
	}
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("webhook URL must start with http:// or https://")
	}
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}

	preset := strings.ToLower(strings.TrimSpace(cfg.Preset))
	if preset == "" {
		preset = "generic"
	}

	var body []byte
	contentType := "application/json; charset=utf-8"

	switch preset {
	case "bark":
		body, _ = json.Marshal(map[string]any{
			"title": ev.Title,
			"body":  ev.Message,
			"group": "HyperVault",
		})
	case "feishu":
		body, _ = json.Marshal(map[string]any{
			"msg_type": "text",
			"content": map[string]string{
				"text": fmt.Sprintf("[HyperVault] %s\n%s", ev.Title, ev.Message),
			},
		})
	case "dingtalk", "wechat":
		body, _ = json.Marshal(map[string]any{
			"msgtype": "text",
			"text": map[string]string{
				"content": fmt.Sprintf("[HyperVault] %s\n%s", ev.Title, ev.Message),
			},
		})
	case "ntfy":
		contentType = "text/plain; charset=utf-8"
		body = []byte(ev.Message)
	default:
		body, _ = json.Marshal(map[string]any{
			"app":       "HyperVault",
			"event":     ev.Type,
			"title":     ev.Title,
			"message":   ev.Message,
			"accountId": ev.AccountID,
			"device":    ev.Device,
			"timestamp": ev.Timestamp,
			"extra":     ev.Extra,
		})
	}

	req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("User-Agent", "HyperVault/"+config.Version)
	if preset == "ntfy" && ev.Title != "" {
		req.Header.Set("Title", ev.Title)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(respBody))
		if len(snippet) > 160 {
			snippet = snippet[:160]
		}
		if snippet != "" {
			return fmt.Errorf("webhook returned HTTP %d: %s", resp.StatusCode, snippet)
		}
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// RedactURL masks query strings and long path tokens for diagnostic logs.
func RedactURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "(invalid-url)"
	}
	path := u.Path
	if len(path) > 6 {
		path = path[:4] + "..."
	}
	return u.Scheme + "://" + u.Host + path
}
