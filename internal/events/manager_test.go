package events

import (
	"net/http/httptest"
	"testing"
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
