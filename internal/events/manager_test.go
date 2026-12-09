package events

import (
	"net/http/httptest"
	"testing"
	"time"
)

func TestSameOriginRejectsCrossSiteWebSockets(t *testing.T) {
	for _, tc := range []struct {
		origin string
		want   bool
	}{
		{"", true},
		{"http://arrgo.lan:8090", true},
		{"https://ARRGO.lan:8090", true},
		{"http://evil.example", false},
		{"http://arrgo.lan:9999", false},
		{"http://arrgo.lan.evil.example:8090", false},
		{"null", false},
	} {
		r := httptest.NewRequest("GET", "/api/admin/ws", nil)
		r.Host = "arrgo.lan:8090"
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		if got := upgrader.CheckOrigin(r); got != tc.want {
			t.Errorf("origin %q: got %v, want %v", tc.origin, got, tc.want)
		}
	}
}

func TestBroadcastNeverBlocksAndKeepsOrder(t *testing.T) {
	m := NewManager()
	// No Run loop drains the queue: Broadcast must still return at once.
	done := make(chan struct{})
	go func() {
		for i := 0; i < 512; i++ {
			m.Broadcast("tick", i)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Broadcast blocked with no consumer")
	}
	for i := 0; i < 256; i++ {
		if got := (<-m.broadcast).Payload; got != i {
			t.Fatalf("event %d delivered as %v: events must stay in order", i, got)
		}
	}
}
