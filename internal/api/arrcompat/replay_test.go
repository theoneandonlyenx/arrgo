package arrcompat

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/quality"

	"github.com/go-chi/chi/v5"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type recorder struct {
	t *testing.T
	r chi.Router
}

func (c recorder) do(method, path string, body []byte) []byte {
	c.t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	rec := httptest.NewRecorder()
	c.r.ServeHTTP(rec, req)
	if rec.Code >= 300 {
		c.t.Fatalf("%s %s = %d: %s", method, path, rec.Code, rec.Body)
	}
	return rec.Body.Bytes()
}

// replay runs the calls Recyclarr makes on a sync: formats first, then the profile with scores, then sizes.
func replay(t *testing.T, c recorder, profileID int) {
	t.Helper()
	var existing []quality.ArrFormat
	json.Unmarshal(c.do("GET", "/customformat", nil), &existing)
	ids := map[string]int{}
	for _, f := range existing {
		ids[f.Name] = f.ID
	}
	var formats []quality.ArrFormat
	json.Unmarshal(fixture(t, "customformats.json"), &formats)
	for _, f := range formats {
		body, _ := json.Marshal(f)
		if id, ok := ids[f.Name]; ok {
			f.ID = id
			body, _ = json.Marshal(f)
			c.do("PUT", "/customformat/"+itoa(id), body)
			continue
		}
		var created quality.ArrFormat
		json.Unmarshal(c.do("POST", "/customformat", body), &created)
		ids[f.Name] = created.ID
	}

	c.do("GET", "/qualityprofile/schema", nil)
	var current map[string]any
	json.Unmarshal(c.do("GET", "/qualityprofile/"+itoa(profileID), nil), &current)
	var sent map[string]any
	json.Unmarshal(fixture(t, "profile_items.json"), &sent)
	current["name"] = "Recyclarr HD"
	for k, v := range sent {
		current[k] = v
	}
	scores := map[string]int{"x265 (HD)": -10000, "WEB Tier 01": 1700, "Big": 0}
	items := []map[string]any{}
	for name, score := range scores {
		items = append(items, map[string]any{"format": ids[name], "name": name, "score": score})
	}
	current["formatItems"] = items
	body, _ := json.Marshal(current)
	c.do("PUT", "/qualityprofile/"+itoa(profileID), body)

	c.do("PUT", "/qualitydefinition/update", fixture(t, "quality_definitions.json"))
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func TestRecyclarrReplayIsIdempotent(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	svc := quality.NewService(quality.NewRepository(db))
	r := chi.NewRouter()
	Register(r, quality.AppRadarr, svc)
	c := recorder{t, r}

	profiles, err := svc.List()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("profiles = %v, %v", profiles, err)
	}
	id := profiles[0].ID

	replay(t, c, id)
	p, _ := svc.Get(id)
	formats, _ := svc.ListFormats()
	defs, _ := svc.ListQualityDefinitions()

	if p.Name != "Recyclarr HD" || !p.UpgradeAllowed || p.MinFormatScore != 10 || p.CutoffFormatScore != 500 {
		t.Fatalf("profile = %+v", p)
	}
	if p.Cutoff != 10 {
		t.Errorf("cutoff = %d, want the group's only member Bluray-1080p (10)", p.Cutoff)
	}
	allowed := map[int]bool{}
	for _, it := range p.Items {
		allowed[it.QualityID] = it.Allowed
	}
	if !allowed[9] || !allowed[10] || allowed[2] || len(p.Items) != 5 {
		t.Errorf("items = %+v", p.Items)
	}
	if len(p.FormatItems) != len(formats) || len(formats) < 3 {
		t.Fatalf("formats = %d, formatItems = %+v", len(formats), p.FormatItems)
	}
	score := map[string]int{}
	for _, f := range p.FormatItems {
		score[f.Name] = f.Score
	}
	if score["x265 (HD)"] != -10000 || score["WEB Tier 01"] != 1700 || score["Big"] != 0 {
		t.Errorf("scores = %v", score)
	}
	for _, d := range defs {
		switch d.Quality.ID {
		case 9:
			if d.MinSize != 12.5 || d.MaxSize != 150 || d.PreferredSize != 95 {
				t.Errorf("WEBDL-1080p = %+v", d)
			}
		case 10:
			if d.MinSize != 15 || d.MaxSize != 0 || d.PreferredSize != 15 {
				t.Errorf("Bluray-1080p = %+v", d)
			}
		}
	}

	var before []byte
	before, _ = json.Marshal([]any{p, formats, defs})
	replay(t, c, id)
	p2, _ := svc.Get(id)
	formats2, _ := svc.ListFormats()
	defs2, _ := svc.ListQualityDefinitions()
	after, _ := json.Marshal([]any{p2, formats2, defs2})
	if !reflect.DeepEqual(before, after) {
		t.Errorf("replay changed state:\nbefore %s\nafter  %s", before, after)
	}
	if p2.PolicyVersion != p.PolicyVersion {
		t.Errorf("policy version bumped %d -> %d on a no-op replay", p.PolicyVersion, p2.PolicyVersion)
	}
}
