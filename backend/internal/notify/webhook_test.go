package notify

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hypervault-nas/hypervault/internal/config"
)

func TestSendPresets(t *testing.T) {
	presets := []string{"generic", "bark", "feishu", "dingtalk", "wechat", "ntfy"}
	for _, preset := range presets {
		t.Run(preset, func(t *testing.T) {
			var gotCT, gotTitle, gotBody string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotCT = r.Header.Get("Content-Type")
				gotTitle = r.Header.Get("Title")
				b, _ := io.ReadAll(r.Body)
				gotBody = string(b)
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			err := Send(config.WebhookConfig{
				Enabled: true,
				URL:     srv.URL,
				Preset:  preset,
			}, Event{
				Type:    "test",
				Title:   "Hello",
				Message: "World",
			})
			if err != nil {
				t.Fatalf("Send(%s) failed: %v", preset, err)
			}
			if preset == "ntfy" {
				if !strings.HasPrefix(gotCT, "text/plain") || gotTitle != "Hello" || gotBody != "World" {
					t.Fatalf("unexpected ntfy payload ct=%q title=%q body=%q", gotCT, gotTitle, gotBody)
				}
			} else {
				var parsed map[string]any
				if err := json.Unmarshal([]byte(gotBody), &parsed); err != nil {
					t.Fatalf("invalid json for %s: %v", preset, err)
				}
			}
		})
	}
}

func TestSendErrorsAndRedact(t *testing.T) {
	if err := Send(config.WebhookConfig{URL: "ftp://bad"}, Event{Title: "t"}); err == nil {
		t.Fatal("expected invalid scheme error")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("bad token"))
	}))
	defer srv.Close()
	if err := Send(config.WebhookConfig{URL: srv.URL}, Event{Title: "t"}); err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("expected HTTP 400 error, got %v", err)
	}
	redacted := RedactURL("https://api.day.app/supersecretkey1234567890?sound=minuet")
	if strings.Contains(redacted, "secret") || strings.Contains(redacted, "sound") {
		t.Fatalf("expected redacted url, got %s", redacted)
	}
}
