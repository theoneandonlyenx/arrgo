package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/rename"
)

type fakeRename struct {
	err       error
	moveRoot  string
	moveType  string
	moveTitle int64
}

func (f *fakeRename) Preview(_ context.Context, mt string, id int64) ([]rename.PreviewItem, error) {
	if f.err != nil {
		return nil, f.err
	}
	if id == 0 {
		return nil, nil
	}
	return []rename.PreviewItem{{ImportedFileID: 7, Title: mt, OldPath: "/a", NewPath: "/b", Subtitles: []rename.SubtitleMove{{Old: "/a.srt", New: "/b.srt"}}}}, nil
}
func (f *fakeRename) Apply(_ context.Context, mt string, id int64) (*rename.Job, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &rename.Job{ID: 3, Kind: "rename", MediaType: mt, TitleID: id, State: "pending"}, nil
}
func (f *fakeRename) Move(_ context.Context, mt string, id int64, root string) (*rename.Job, error) {
	f.moveType, f.moveTitle, f.moveRoot = mt, id, root
	if f.err != nil {
		return nil, f.err
	}
	return &rename.Job{ID: 4, Kind: "move", MediaType: mt, TitleID: id, TargetRoot: root, State: "pending"}, nil
}
func (f *fakeRename) Job(_ context.Context, id int64) (*rename.Job, error) {
	if id != 3 {
		return nil, fmt.Errorf("%w: job %d", rename.ErrNotFound, id)
	}
	return &rename.Job{ID: 3, State: "running", Items: []rename.Item{{ID: 1, State: "done"}}}, nil
}
func (f *fakeRename) ActiveJobs(context.Context) ([]rename.Job, error) {
	return []rename.Job{{ID: 3, State: "running"}}, nil
}

func renameRouter(src RenameSource) chi.Router {
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	if src != nil {
		h.SetRename(src)
	}
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	return r
}

func call(r chi.Router, method, path, body string) *httptest.ResponseRecorder {
	return serve(r, httptest.NewRequest(method, path, strings.NewReader(body)))
}

func TestRenameUnavailableWithoutSource(t *testing.T) {
	r := renameRouter(nil)
	for _, c := range [][2]string{{"POST", "/rename/preview"}, {"POST", "/rename"}, {"GET", "/rename/jobs/1"}, {"GET", "/rename/jobs?active=1"}, {"POST", "/movie/1/move"}, {"POST", "/shows/1/move"}} {
		if rec := call(r, c[0], c[1], `{}`); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%v: %d", c, rec.Code)
		}
	}
}

func TestRenamePreviewAndApplyShapes(t *testing.T) {
	r := renameRouter(&fakeRename{})
	rec := call(r, "POST", "/rename/preview", `{"mediaType":"movie","titleId":1}`)
	var prev struct {
		Items []struct {
			ImportedFileID int64
			Title          string
			OldPath        string
			NewPath        string
			Conflict       string
			Subtitles      []struct{ Old, New string }
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &prev); err != nil || rec.Code != 200 || len(prev.Items) != 1 || prev.Items[0].Subtitles[0].New != "/b.srt" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rec := call(r, "POST", "/rename/preview", `{"mediaType":"movie","titleId":0}`); !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("empty preview = %s", rec.Body)
	}
	rec = call(r, "POST", "/rename", `{"mediaType":"show","titleId":0}`)
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"mediaType":"show"`) || !strings.Contains(rec.Body.String(), `"state":"pending"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rec := call(r, "POST", "/rename", `nope`); rec.Code != 400 {
		t.Fatalf("bad body %d", rec.Code)
	}
}

func TestMoveRoutesReachTheirHandlersBesideTheTitleRoutes(t *testing.T) {
	f := &fakeRename{}
	r := renameRouter(f)
	rec := call(r, "POST", "/movie/12/move", `{"rootFolderPath":"/m2"}`)
	if rec.Code != http.StatusAccepted || f.moveType != "movie" || f.moveTitle != 12 || f.moveRoot != "/m2" || !strings.Contains(rec.Body.String(), `"targetRoot":"/m2"`) {
		t.Fatalf("%d %s %+v", rec.Code, rec.Body, f)
	}
	if rec := call(r, "POST", "/shows/5/move", `{"rootFolderPath":"/t2"}`); rec.Code != http.StatusAccepted || f.moveType != "show" || f.moveTitle != 5 {
		t.Fatalf("%d %+v", rec.Code, f)
	}
	if rec := call(r, "POST", "/movie/x/move", `{}`); rec.Code != 400 {
		t.Fatalf("bad id %d", rec.Code)
	}
}

func TestRenameErrorsMapToStatuses(t *testing.T) {
	for err, want := range map[error]int{
		fmt.Errorf("%w: x", rename.ErrNotFound): 404,
		fmt.Errorf("%w: x", rename.ErrConflict): 409,
		fmt.Errorf("%w: x", rename.ErrInvalid):  400,
		fmt.Errorf("disk on fire"):              500,
	} {
		r := renameRouter(&fakeRename{err: err})
		if rec := call(r, "POST", "/rename", `{"mediaType":"movie","titleId":1}`); rec.Code != want {
			t.Errorf("%v -> %d, want %d", err, rec.Code, want)
		}
		if rec := call(r, "POST", "/movie/1/move", `{"rootFolderPath":"/x"}`); rec.Code != want {
			t.Errorf("move %v -> %d, want %d", err, rec.Code, want)
		}
	}
}

func TestRenameJobRoutes(t *testing.T) {
	r := renameRouter(&fakeRename{})
	if rec := call(r, "GET", "/rename/jobs/3", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"items":[{"id":1`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rec := call(r, "GET", "/rename/jobs/9", ""); rec.Code != 404 {
		t.Fatalf("unknown job %d", rec.Code)
	}
	if rec := call(r, "GET", "/rename/jobs?active=1", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"id":3`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}
