package cli

import (
	"slices"
	"testing"

	dbgen "github.com/Yamakaja/partrack/internal/db/gen"
)

// The CLI's vocabulary must be exactly the server's enum: a stale name fails
// every request that uses it with a 400 from the server.
func TestOrderStatusesMatchServerEnum(t *testing.T) {
	server := []string{
		string(dbgen.OrderStatusDraft),
		string(dbgen.OrderStatusExported),
		string(dbgen.OrderStatusSubmitted),
		string(dbgen.OrderStatusPlaced),
		string(dbgen.OrderStatusPartiallyReceived),
		string(dbgen.OrderStatusReceived),
		string(dbgen.OrderStatusCancelled),
	}
	if !slices.Equal(orderStatuses, server) {
		t.Errorf("orderStatuses = %v, want the server enum %v", orderStatuses, server)
	}
}

func TestNormalizeOrderStatus(t *testing.T) {
	cases := []struct {
		in   []string
		want []string
	}{
		{[]string{"open"}, []string{"draft", "exported", "submitted", "placed", "partially_received"}},
		{[]string{"outstanding"}, []string{"draft", "exported", "submitted", "placed", "partially_received"}},
		{[]string{"Partially-Received"}, []string{"partially_received"}},
		{[]string{"placed,received"}, []string{"placed", "received"}},
	}
	for _, c := range cases {
		got, err := normalizeOrderStatus(c.in)
		if err != nil {
			t.Errorf("normalizeOrderStatus(%v): %v", c.in, err)
			continue
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("normalizeOrderStatus(%v) = %v, want %v", c.in, got, c.want)
		}
	}
	for _, bad := range []string{"confirmed", "shipped"} {
		if _, err := normalizeOrderStatus([]string{bad}); err == nil {
			t.Errorf("normalizeOrderStatus(%q) accepted a status the server does not have", bad)
		}
	}
}
