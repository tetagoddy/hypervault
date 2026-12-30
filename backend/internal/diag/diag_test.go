package diag

import (
	"strings"
	"testing"
)

func TestHubRingAndSSE(t *testing.T) {
	h := NewHub(3)
	ch, unsub := h.Subscribe()
	defer unsub()

	h.Info("sys", "a1", "first", nil)
	h.Warn("sys", "a1", "second", nil)
	h.Error("sys", "a2", "third", nil)
	h.Info("sys", "a2", "fourth", nil)

	select {
	case e := <-ch:
		if e.Message != "first" {
			t.Fatalf("got %q want first", e.Message)
		}
	default:
		t.Fatal("expected SSE event")
	}

	recent := h.Recent(10, "all", "", "")
	if len(recent) != 3 || recent[0].Message != "second" || recent[2].Message != "fourth" {
		t.Fatalf("unexpected ring buffer: %+v", recent)
	}

	jsonl, err := h.ExportJSONL()
	if err != nil || !strings.Contains(string(jsonl), `"fourth"`) {
		t.Fatalf("unexpected JSONL export: %v %q", err, string(jsonl))
	}
}
