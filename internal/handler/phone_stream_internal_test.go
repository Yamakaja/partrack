package handler

import (
	"encoding/json"
	"testing"

	"github.com/Yamakaja/partrack/internal/worker"
)

// The phone's /scan/stream forwards collection_changed from the team hub so
// its list views refetch; nothing else on the hub is meant for the phone.
func TestPhoneStreamEvent(t *testing.T) {
	msg, ok := phoneStreamEvent(worker.Event{
		Type: "collection_changed",
		Data: json.RawMessage(`{"collection_id":"abc"}`),
	})
	if !ok {
		t.Fatal("collection_changed was not forwarded")
	}
	var got map[string]any
	if err := json.Unmarshal(msg, &got); err != nil {
		t.Fatalf("forwarded message is not JSON: %v", err)
	}
	if got["type"] != "collection_changed" || got["collection_id"] != "abc" {
		t.Errorf("forwarded message = %v, want flat {type, collection_id}", got)
	}

	for _, typ := range []string{"part_changed", "cart_changed", "scanner_activity", "scan_session_changed"} {
		if _, ok := phoneStreamEvent(worker.Event{Type: typ, Data: json.RawMessage(`{}`)}); ok {
			t.Errorf("%s must not reach the phone stream", typ)
		}
	}
}
