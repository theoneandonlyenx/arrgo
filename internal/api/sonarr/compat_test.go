package sonarr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/tags"
)

func tagTestHandler(t *testing.T) *Handler {
	t.Helper()
	db := newSeriesTestDB(t)
	t.Cleanup(func() { db.Close() })
	h := &Handler{}
	h.SetServices(arrcommon.Services{Tags: tags.NewStore(db.DB)})
	return h
}

func TestCreateTagAcceptsValidLabel(t *testing.T) {
	h := tagTestHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/tag", strings.NewReader(`{"label":"requester-bob"}`))
	rr := httptest.NewRecorder()
	h.handleCreateTag(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status=%d, want 201", rr.Code)
	}
	var tag Tag
	if err := json.NewDecoder(rr.Body).Decode(&tag); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if tag.Label != "requester-bob" {
		t.Fatalf("label=%q, want requester-bob", tag.Label)
	}
	if tag.ID <= 0 {
		t.Fatalf("id=%d, want stable positive id", tag.ID)
	}
}

func TestCreateTagIsIdempotent(t *testing.T) {
	h := tagTestHandler(t)
	var first int
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/tag", strings.NewReader(`{"label":"requester-bob"}`))
		rr := httptest.NewRecorder()
		h.handleCreateTag(rr, req)
		if rr.Code != http.StatusCreated {
			t.Fatalf("status=%d, want 201", rr.Code)
		}
		var tag Tag
		if err := json.NewDecoder(rr.Body).Decode(&tag); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = tag.ID
		} else if tag.ID != first {
			t.Fatalf("id changed across repeat delivery: %d -> %d", first, tag.ID)
		}
	}
}

func TestCreateTagRejectsInvalidBodies(t *testing.T) {
	h := tagTestHandler(t)
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "malformed", body: "{"},
		{name: "missing label", body: `{}`},
		{name: "blank label", body: `{"label":"   "}`},
		{name: "wrong type", body: `{"label":42}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/tag", strings.NewReader(tc.body))
			rr := httptest.NewRecorder()
			h.handleCreateTag(rr, req)
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("status=%d, want 400", rr.Code)
			}
		})
	}
}

func TestRefreshMonitoredDownloadsIsNoop(t *testing.T) {
	h := &Handler{}
	req := httptest.NewRequest(http.MethodPost, "/command", strings.NewReader(`{"name":"RefreshMonitoredDownloads"}`))
	rr := httptest.NewRecorder()
	h.handleCommand(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status=%d, want 201", rr.Code)
	}
	var cmd Command
	if err := json.NewDecoder(rr.Body).Decode(&cmd); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if cmd.Name != "RefreshMonitoredDownloads" {
		t.Fatalf("name=%q, want RefreshMonitoredDownloads", cmd.Name)
	}
	if cmd.Status != "completed" {
		t.Fatalf("command must complete as a no-op: %+v", cmd)
	}
}
