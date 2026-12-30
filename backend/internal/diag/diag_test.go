package diag

import (
	"strings"
	"sync"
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

func TestHubConcurrentLogAndUnsubscribeNoPanic(t *testing.T) {
	h := NewHub(128)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				h.Info("stress", "a1", "msg", map[string]any{"w": id, "n": j})
			}
		}(i)
	}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 250; j++ {
				_, unsub := h.Subscribe()
				unsub()
			}
		}()
	}
	wg.Wait()
}
