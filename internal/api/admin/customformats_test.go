package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

func TestCustomFormatEndpoints(t *testing.T) {
	router := qualityTestRouter(quality.NewService(quality.NewRepository(newQualityTestDB(t))))
	do := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}
	const spec = `{"name":"Mine","specifications":[{"name":"t","implementation":"ReleaseTitleSpecification","negate":false,"required":false,"value":"mine"}]}`

	rec := do(http.MethodGet, "/custom-formats", "")
	var list []indexer.CustomFormat
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list) != 16 {
		t.Fatalf("list = %d %d formats", rec.Code, len(list))
	}
	rec = do(http.MethodPost, "/custom-formats", spec)
	var created indexer.CustomFormat
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &created) != nil || created.ID == 0 {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("create content type = %q", got)
	}
	for body, want := range map[string]int{
		spec: http.StatusConflict,
		`{"name":"Bad","specifications":[{"name":"t","implementation":"ReleaseTitleSpecification","value":"("}]}`: http.StatusBadRequest,
		`{"name":"x","bogus":1}`: http.StatusBadRequest,
	} {
		if rec := do(http.MethodPost, "/custom-formats", body); rec.Code != want {
			t.Errorf("POST %s = %d, want %d", body, rec.Code, want)
		}
	}
	id := "/custom-formats/" + strconv.Itoa(created.ID)
	if rec := do(http.MethodPut, id, strings.Replace(spec, `"mine"`, `"changed"`, 1)); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "changed") {
		t.Errorf("update = %d %s", rec.Code, rec.Body)
	}
	if rec := do(http.MethodPut, "/custom-formats/9999", spec); rec.Code != http.StatusNotFound {
		t.Errorf("update missing = %d", rec.Code)
	}
	if rec := do(http.MethodGet, id, ""); rec.Code != http.StatusOK {
		t.Errorf("get = %d", rec.Code)
	}
	rec = do(http.MethodGet, id+"/export?app=radarr", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") || !strings.Contains(rec.Body.String(), `"fields"`) {
		t.Errorf("export = %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	if rec := do(http.MethodGet, id+"/export?app=lidarr", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("export bad app = %d", rec.Code)
	}
	trash := `{"name":"Imp","specifications":[{"name":"r","implementation":"ResolutionSpecification","fields":{"value":2160}}]}`
	for i := 0; i < 2; i++ {
		rec = do(http.MethodPost, "/custom-formats/import?app=sonarr", trash)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"2160"`) {
			t.Fatalf("import = %d %s", rec.Code, rec.Body)
		}
	}
	if rec := do(http.MethodPost, "/custom-formats/import?app=nope", trash); rec.Code != http.StatusBadRequest {
		t.Errorf("import bad app = %d", rec.Code)
	}
	if rec := do(http.MethodPost, "/custom-formats/import", "garbage"); rec.Code != http.StatusBadRequest {
		t.Errorf("import garbage = %d", rec.Code)
	}
	if rec := do(http.MethodDelete, id, ""); rec.Code != http.StatusNoContent {
		t.Errorf("delete = %d", rec.Code)
	}
	if rec := do(http.MethodDelete, id, ""); rec.Code != http.StatusNotFound {
		t.Errorf("delete again = %d", rec.Code)
	}
	if rec := do(http.MethodGet, "/custom-formats/abc", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("bad id = %d", rec.Code)
	}
	rec = do(http.MethodGet, "/quality-definitions", "")
	var defs []quality.QualityDefinition
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &defs) != nil || len(defs) == 0 {
		t.Fatalf("definitions = %d", rec.Code)
	}
	defs[1].MaxSize = defs[1].PreferredSize + 5
	body, _ := json.Marshal(defs[1:2])
	if rec := do(http.MethodPut, "/quality-definitions", string(body)); rec.Code != http.StatusOK {
		t.Errorf("put definitions = %d %s", rec.Code, rec.Body)
	}
	defs[1].MinSize = -1
	body, _ = json.Marshal(defs[1:2])
	if rec := do(http.MethodPut, "/quality-definitions", string(body)); rec.Code != http.StatusBadRequest {
		t.Errorf("bad definitions = %d", rec.Code)
	}
}

func TestCustomFormatStorageFailureIsInternalError(t *testing.T) {
	db := newQualityTestDB(t)
	router := qualityTestRouter(quality.NewService(quality.NewRepository(db)))
	if _, err := db.Exec(`DROP TABLE custom_formats`); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	body := `{"name":"Mine","specifications":[{"name":"t","implementation":"ReleaseTitleSpecification","value":"mine"}]}`
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/custom-formats", strings.NewReader(body)))
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "custom_formats") {
		t.Fatalf("storage failure = %d %q", rec.Code, rec.Body)
	}
}
