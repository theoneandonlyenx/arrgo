package notifications

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakePusher struct{ title, url string }

func (f *fakePusher) PushImported(title, _, url, _ string) { f.title, f.url = title, url }

func TestImportPushesOnlyTitledMedia(t *testing.T) {
	p := &fakePusher{}
	s := &Service{push: p}
	s.pushImport(&NotificationPayload{MoviePath: "/m/x.mkv"})
	if p.title != "" {
		t.Fatalf("path-only import pushed %q", p.title)
	}
	s.pushImport(&NotificationPayload{MovieID: 7, MovieTitle: "Heat"})
	if p.title != "Heat is ready" || p.url != "#movie/7" {
		t.Fatalf("got %q %q", p.title, p.url)
	}
}

func TestSendErrorOmitsURLSecrets(t *testing.T) {
	err := send(context.Background(), http.MethodPost, "http://127.0.0.1:1/hook?apikey=top-secret", nil, nil)
	if err == nil || strings.Contains(err.Error(), "top-secret") {
		t.Fatalf("error = %v, want a transport error without the URL", err)
	}
}

func TestSendRejectsNon2xx(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad token", http.StatusUnauthorized)
	}))
	defer server.Close()
	err := sendJSON(context.Background(), http.MethodPost, server.URL+"/x?token=top-secret", map[string]string{"a": "b"}, nil)
	if err == nil || !strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "top-secret") {
		t.Fatalf("error = %v, want 401 without the URL", err)
	}
}

func TestClipCountsRunes(t *testing.T) {
	if got := clip("héllo wörld", 5); got != "héll…" {
		t.Errorf("clip = %q", got)
	}
	if got := clip("short", 5); got != "short" {
		t.Errorf("clip = %q", got)
	}
}
