package diag

import (
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Entry represents one structured diagnostic log record.
type Entry struct {
	Seq       uint64         `json:"seq"`
	Timestamp string         `json:"ts"`
	Level     string         `json:"level"` // info, warn, error, debug
	Source    string         `json:"source"`
	AccountID string         `json:"accountId,omitempty"`
	Message   string         `json:"message"`
	Data      map[string]any `json:"data,omitempty"`
}

// Hub maintains a bounded ring buffer and fans out entries to live SSE subscribers.
type Hub struct {
	mu      sync.RWMutex
	entries []Entry
	maxSize int
	seq     atomic.Uint64
	subs    map[chan Entry]struct{}
}

func NewHub(maxSize int) *Hub {
	if maxSize <= 0 {
		maxSize = 2000
	}
	return &Hub{
		entries: make([]Entry, 0, maxSize),
		maxSize: maxSize,
		subs:    make(map[chan Entry]struct{}),
	}
}

func (h *Hub) Log(level, source, accountID, message string, data map[string]any) Entry {
	entry := Entry{
		Seq:       h.seq.Add(1),
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Level:     strings.ToLower(level),
		Source:    source,
		AccountID: accountID,
		Message:   message,
		Data:      data,
	}

	h.mu.Lock()
	if len(h.entries) >= h.maxSize {
		copy(h.entries, h.entries[1:])
		h.entries[len(h.entries)-1] = entry
	} else {
		h.entries = append(h.entries, entry)
	}
	subs := make([]chan Entry, 0, len(h.subs))
	for ch := range h.subs {
		subs = append(subs, ch)
	}
	h.mu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- entry:
		default:
			// Drop on slow SSE client to avoid blocking producers.
		}
	}
	return entry
}

func (h *Hub) Info(source, accountID, message string, data map[string]any) {
	h.Log("info", source, accountID, message, data)
}

func (h *Hub) Warn(source, accountID, message string, data map[string]any) {
	h.Log("warn", source, accountID, message, data)
}

func (h *Hub) Error(source, accountID, message string, data map[string]any) {
	h.Log("error", source, accountID, message, data)
}

func (h *Hub) Recent(limit int, level, accountID, query string) []Entry {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if limit <= 0 || limit > len(h.entries) {
		limit = len(h.entries)
	}
	q := strings.ToLower(strings.TrimSpace(query))
	lv := strings.ToLower(strings.TrimSpace(level))
	acct := strings.TrimSpace(accountID)

	out := make([]Entry, 0, limit)
	for i := len(h.entries) - 1; i >= 0 && len(out) < limit; i-- {
		e := h.entries[i]
		if lv != "" && lv != "all" && e.Level != lv {
			continue
		}
		if acct != "" && e.AccountID != acct {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(e.Message), q) && !strings.Contains(strings.ToLower(e.Source), q) {
			continue
		}
		out = append(out, e)
	}
	// Reverse to chronological order
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func (h *Hub) Subscribe() (chan Entry, func()) {
	ch := make(chan Entry, 64)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	unsub := func() {
		h.mu.Lock()
		if _, ok := h.subs[ch]; ok {
			delete(h.subs, ch)
			close(ch)
		}
		h.mu.Unlock()
	}
	return ch, unsub
}

func (h *Hub) ExportJSONL() ([]byte, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var buf strings.Builder
	for _, e := range h.entries {
		b, err := json.Marshal(e)
		if err != nil {
			return nil, err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return []byte(buf.String()), nil
}
