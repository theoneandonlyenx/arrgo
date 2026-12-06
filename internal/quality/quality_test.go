package quality

import (
	"errors"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"reflect"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func setupTestDB(t *testing.T) *database.DB {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatalf("failed to create test db: %v", err)
	}
	return db
}

func TestGetQualityByAttributesMatchesPolicyMapping(t *testing.T) {
	for _, tc := range []struct {
		parsed parser.ParsedRelease
		want   int
	}{
		{parser.ParsedRelease{Resolution: "1080p"}, 9},
		{parser.ParsedRelease{Source: "WEBRip", Resolution: "576p"}, 3},
		{parser.ParsedRelease{Source: "HDTV", Resolution: "540p"}, 2},
		{parser.ParsedRelease{Source: "BluRay", Resolution: "1080p"}, 10},
		{parser.ParsedRelease{Source: "CAM", Resolution: "1080p", PreRetail: true}, 1},
		{parser.ParsedRelease{}, 1},
	} {
		if got := GetQualityByAttributes(&tc.parsed).ID; got != tc.want || got != indexer.QualityIDFor(&tc.parsed) {
			t.Errorf("GetQualityByAttributes(%+v) = %d, want %d", tc.parsed, got, tc.want)
		}
	}
}

func TestRepository_CreateAndGet(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	repo := NewRepository(db)

	p := &QualityProfile{
		Name:           "Test Profile",
		UpgradeAllowed: true,
		Cutoff:         10,
		Items: []QualityProfileItem{
			{QualityID: 1, Allowed: true},
			{QualityID: 10, Allowed: true},
			{QualityID: 2, Allowed: false},
		},
	}

	err := repo.Create(p)
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	if p.ID == 0 {
		t.Error("Expected ID to be set")
	}

	found, err := repo.Get(p.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}

	if found.Name != "Test Profile" {
		t.Errorf("Expected name 'Test Profile', got '%s'", found.Name)
	}
	if len(found.Items) != 3 {
		t.Errorf("Expected 3 items, got %d", len(found.Items))
	}
}

func TestRepository_Update(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	repo := NewRepository(db)

	p := &QualityProfile{
		Name: "Initial",
		Items: []QualityProfileItem{
			{QualityID: 1, Allowed: true},
		},
	}
	repo.Create(p)

	p.Name = "Updated"
	p.Items = []QualityProfileItem{
		{QualityID: 1, Allowed: false},
		{QualityID: 2, Allowed: true},
	}

	err := repo.Update(p)
	if err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	found, _ := repo.Get(p.ID)
	if found.Name != "Updated" {
		t.Error("Name not updated")
	}
	if len(found.Items) != 2 {
		t.Errorf("Expected 2 items, got %d", len(found.Items))
	}
}

func TestRepository_Delete(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	repo := NewRepository(db)

	p := &QualityProfile{Name: "To Delete"}
	repo.Create(p)

	err := repo.Delete(p.ID)
	if err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	found, _ := repo.Get(p.ID)
	if found != nil {
		t.Error("Profile still exists after delete")
	}
}

func TestService_DefaultProfile(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	repo := NewRepository(db)
	svc := NewService(repo)

	profiles, _ := svc.List()
	want := map[string]struct {
		cutoff    int
		ids       []int
		preferred []int
		version   int
	}{
		"Any":      {10, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}, []int{14, 13, 12, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1, 15, 11}, 6},
		"HD-720p":  {7, []int{5, 6, 7}, []int{7, 6, 5}, 5},
		"HD-1080p": {11, []int{8, 9, 10, 11}, []int{10, 9, 8, 11}, 6},
		"Ultra-HD": {15, []int{12, 13, 14, 15}, []int{14, 13, 12, 15}, 5},
	}
	if len(profiles) != len(want) {
		t.Fatalf("default profile count = %d, want %d: %#v", len(profiles), len(want), profiles)
	}
	for _, profile := range profiles {
		expected, ok := want[profile.Name]
		if !ok {
			t.Fatalf("unexpected default profile %q", profile.Name)
		}
		var ids []int
		for _, item := range profile.Items {
			if item.Allowed {
				ids = append(ids, item.QualityID)
			}
		}
		cfg := defaultTierByName(profile.Name)
		if profile.Cutoff != expected.cutoff || !reflect.DeepEqual(ids, expected.ids) || !reflect.DeepEqual(profile.Policy.PreferredQualityIDs, expected.preferred) || !profile.Policy.BlockForeignOnly || profile.PolicyVersion != expected.version {
			t.Errorf("profile %q = %#v, want cutoff/IDs/preferred/blockForeignOnly/version %d/%v/%v/true/%d", profile.Name, profile, expected.cutoff, expected.ids, expected.preferred, expected.version)
		}
		if !reflect.DeepEqual(profile.Policy, defaultQualityPolicy(cfg)) {
			t.Errorf("profile %q policy %#v, want seeded default %#v", profile.Name, profile.Policy, defaultQualityPolicy(cfg))
		}
		if policy := profile.Policy; len(policy.AllowedCodecs) > 0 || len(policy.BlockedCodecs) > 0 || policy.Block10Bit || policy.BlockHDR || policy.BlockDV || !reflect.DeepEqual(policy.PreferredCodecs, cfg.codecs) || policy.PreferredSizeBytes != cfg.sizeBytes {
			t.Errorf("profile %q policy %#v adds a codec, bit-depth or HDR guard", profile.Name, policy)
		}
		evaluation := indexer.EvaluatePolicy(indexer.NormalizedCandidate{QualityID: profile.Cutoff}, profile.EvaluationPolicy())
		if evaluation.Total <= 0 {
			t.Errorf("persisted default profile %q evaluates cutoff %d with score %v, want nonzero", profile.Name, profile.Cutoff, evaluation.Total)
		}
	}
}

func TestService_ProfileUpdateIncrementsPolicyVersion(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	svc := NewService(NewRepository(db))
	profile, err := svc.Get(1)
	if err != nil {
		t.Fatal(err)
	}
	before := profile.PolicyVersion
	profile.Name = "Any Updated"
	if err := svc.Update(profile); err != nil {
		t.Fatal(err)
	}
	updated, err := svc.Get(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.PolicyVersion != before+1 {
		t.Fatalf("policy version = %d, want %d", updated.PolicyVersion, before+1)
	}
}

func TestService_ProfileUpdateUsesPolicyVersionCAS(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	svc := NewService(NewRepository(db))
	current, err := svc.Get(1)
	if err != nil {
		t.Fatal(err)
	}
	stale := *current
	current.Name = "Current Update"
	if err := svc.Update(current); err != nil {
		t.Fatal(err)
	}
	if current.PolicyVersion != stale.PolicyVersion+1 {
		t.Fatalf("successful version = %d, want %d", current.PolicyVersion, stale.PolicyVersion+1)
	}
	stale.Name = "Stale Update"
	if err := svc.Update(&stale); !errors.Is(err, ErrStalePolicyVersion) {
		t.Fatalf("stale update error = %v, want ErrStalePolicyVersion", err)
	}
	stored, err := svc.Get(1)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Name != "Current Update" || stored.PolicyVersion != current.PolicyVersion {
		t.Fatalf("stored profile = %+v, want only successful update", stored)
	}
}

func TestServiceDeleteRejectsReferencedProfiles(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	svc := NewService(NewRepository(db))
	movieProfile := &QualityProfile{Name: "Movie Reference"}
	if err := svc.Create(movieProfile); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO movies (tmdb_id, title, quality_profile_id) VALUES (?, ?, ?)`, 999001, "Referenced", movieProfile.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(movieProfile.ID); !errors.Is(err, ErrInUse) {
		t.Fatalf("movie-referenced delete error = %v, want ErrInUse", err)
	}
	if profile, err := svc.Get(movieProfile.ID); err != nil || profile == nil {
		t.Fatalf("movie-referenced profile = %+v, %v; want retained", profile, err)
	}

	intentProfile := &QualityProfile{Name: "Intent Reference"}
	if err := svc.Create(intentProfile); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO fulfillment_intents (media_type, external_key, title, quality_profile_id, state, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, "movie", "tmdb:999002", "Referenced intent", intentProfile.ID, "wanted", "2025-01-01T00:00:00Z", "2025-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(intentProfile.ID); !errors.Is(err, ErrInUse) {
		t.Fatalf("intent-referenced delete error = %v, want ErrInUse", err)
	}
	showProfile := &QualityProfile{Name: "Show Reference"}
	if err := svc.Create(showProfile); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO shows (tmdb_id, title, quality_profile_id) VALUES (?, ?, ?)`, 999003, "Referenced show", showProfile.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(showProfile.ID); !errors.Is(err, ErrInUse) {
		t.Fatalf("show-referenced delete error = %v, want ErrInUse", err)
	}
	if err := svc.Delete(999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing delete error = %v, want ErrNotFound", err)
	}
}

func newFormatService(t *testing.T) *Service {
	t.Helper()
	db := setupTestDB(t)
	t.Cleanup(func() { db.Close() })
	return NewService(NewRepository(db))
}

func profileVersion(t *testing.T, svc *Service) int {
	t.Helper()
	p, err := svc.Get(1)
	if err != nil {
		t.Fatal(err)
	}
	return p.PolicyVersion
}

func TestDefaultPackCompilesAndMatches(t *testing.T) {
	svc := newFormatService(t)
	formats, err := svc.ListFormats()
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	var scored []indexer.ScoredFormat
	for _, f := range formats {
		cf, err := indexer.CompileFormat(f)
		if err != nil {
			t.Fatalf("seeded format %q: %v", f.Name, err)
		}
		names[f.Name] = true
		scored = append(scored, indexer.ScoredFormat{Format: cf, Score: 1})
	}
	for _, n := range []string{"Repack/Proper", "Repack v2", "Repack v3", "LQ", "BR-DISK", "x265 (HD)", "AMZN", "ATVP", "DSNP", "HMAX", "MAX", "HULU", "NF", "PCOK", "PMTP", "iT"} {
		if !names[n] {
			t.Errorf("default pack lacks %q", n)
		}
	}
	cases := map[string]string{
		"Movie.2020.1080p.WEB-DL.x265-GRP":         "x265 (HD)",
		"Movie.2020.1080p.AMZN.WEB-DL.DDP5.1-GRP":  "AMZN",
		"Movie.2020.1080p.BluRay.x264-YTS":         "LQ",
		"Movie.2020.PROPER.1080p.BluRay.x264-GRP":  "Repack/Proper",
		"Movie.2020.REPACK2.1080p.BluRay.x264-GRP": "Repack v2",
	}
	for title, want := range cases {
		parsed := parser.Parse(title)
		matched, _ := indexer.MatchFormats(scored, indexer.FormatInput{Title: title, Parsed: parsed})
		found := false
		for _, m := range matched {
			found = found || m == want
		}
		if !found {
			t.Errorf("%q matched %v, want %q", title, matched, want)
		}
	}
	p, err := svc.Get(1)
	if err != nil {
		t.Fatal(err)
	}
	scores := map[string]int{}
	for _, item := range p.FormatItems {
		scores[item.Name] = item.Score
	}
	if len(p.FormatItems) != len(formats) || scores["Repack v3"] != 200 || scores["LQ"] != -10000 || scores["BR-DISK"] != -10000 || scores["NF"] != 0 {
		t.Errorf("seeded scores = %v", scores)
	}
	if len(p.Formats) != 5 {
		t.Errorf("compiled scored formats = %d, want 5", len(p.Formats))
	}
}

func TestFormatCRUDValidationAndVersionBumps(t *testing.T) {
	svc := newFormatService(t)
	f := &indexer.CustomFormat{Name: "Mine", Specifications: []indexer.FormatSpecification{{Name: "t", Implementation: indexer.SpecReleaseTitle, Value: "mine"}}}
	if err := svc.CreateFormat(f); err != nil || f.ID == 0 {
		t.Fatalf("create: %v id=%d", err, f.ID)
	}
	before := profileVersion(t, svc)
	if err := svc.CreateFormat(&indexer.CustomFormat{Name: "mine"}); !errors.Is(err, ErrFormatNameTaken) {
		t.Errorf("duplicate name error = %v", err)
	}
	bad := &indexer.CustomFormat{Name: "Bad", Specifications: []indexer.FormatSpecification{{Name: "t", Implementation: indexer.SpecReleaseTitle, Value: "("}}}
	if err := svc.CreateFormat(bad); err == nil {
		t.Error("invalid regex accepted")
	}
	if profileVersion(t, svc) != before {
		t.Error("creating a format bumped policy versions")
	}
	same := *f
	if err := svc.UpdateFormat(&same); err != nil || profileVersion(t, svc) != before {
		t.Errorf("no-op update err=%v bumped=%v", err, profileVersion(t, svc) != before)
	}
	f.Specifications[0].Value = "other"
	if err := svc.UpdateFormat(f); err != nil || profileVersion(t, svc) != before+1 {
		t.Errorf("update err=%v version=%d want %d", err, profileVersion(t, svc), before+1)
	}
	if err := svc.UpdateFormat(&indexer.CustomFormat{ID: 999, Name: "x"}); !errors.Is(err, ErrFormatNotFound) {
		t.Errorf("update missing = %v", err)
	}
	if got, _ := svc.GetFormat(12345); got != nil {
		t.Error("GetFormat of a missing id should be nil")
	}

	p, _ := svc.Get(1)
	for i := range p.FormatItems {
		if p.FormatItems[i].Format == f.ID {
			p.FormatItems[i].Score = 50
		}
	}
	if err := svc.Update(p); err != nil {
		t.Fatal(err)
	}
	p, _ = svc.Get(1)
	if len(p.Formats) != 6 {
		t.Fatalf("scored formats = %d, want 6", len(p.Formats))
	}
	if err := svc.DeleteFormat(f.ID); err != nil {
		t.Fatal(err)
	}
	p, _ = svc.Get(1)
	if len(p.Formats) != 5 || len(p.FormatItems) != 16 {
		t.Errorf("after delete: scored=%d items=%d", len(p.Formats), len(p.FormatItems))
	}
	if err := svc.DeleteFormat(f.ID); !errors.Is(err, ErrFormatNotFound) {
		t.Errorf("second delete = %v", err)
	}
}

func TestProfileRejectsUnknownAndDuplicateFormats(t *testing.T) {
	svc := newFormatService(t)
	p, _ := svc.Get(1)
	p.FormatItems = []FormatItem{{Format: 999, Score: 5}}
	if err := svc.Update(p); err == nil {
		t.Error("unknown format id accepted")
	}
	p.FormatItems = []FormatItem{{Format: 1, Score: 5}, {Format: 1, Score: 6}}
	if err := svc.Update(p); err == nil {
		t.Error("duplicate format id accepted")
	}
}

const trashSample = `[{"trash_id":"abc","trash_scores":{"default":5},"name":"Tagged","includeCustomFormatWhenRenaming":true,"specifications":[
{"name":"Title","implementation":"ReleaseTitleSpecification","negate":false,"required":true,"fields":{"value":"\\btag\\b"}},
{"name":"WEB","implementation":"SourceSpecification","negate":false,"required":false,"fields":{"value":7}},
{"name":"1080","implementation":"ResolutionSpecification","negate":true,"required":false,"fields":{"value":1080}},
{"name":"Size","implementation":"SizeSpecification","negate":false,"required":false,"fields":{"min":1,"max":10}},
{"name":"Lang","implementation":"LanguageSpecification","negate":false,"required":false,"fields":{"value":2,"exceptLanguage":true}}]}]`

func TestImportFormatsIsIdempotentAndRoundTrips(t *testing.T) {
	svc := newFormatService(t)
	before := profileVersion(t, svc)
	formats, err := svc.ImportFormats(AppRadarr, []byte(trashSample))
	if err != nil || len(formats) != 1 {
		t.Fatalf("import: %v %v", err, formats)
	}
	f := formats[0]
	want := []indexer.FormatSpecification{
		{Name: "Title", Implementation: indexer.SpecReleaseTitle, Required: true, Value: `\btag\b`},
		{Name: "WEB", Implementation: indexer.SpecSource, Value: "webdl"},
		{Name: "1080", Implementation: indexer.SpecResolution, Negate: true, Value: "1080"},
		{Name: "Size", Implementation: indexer.SpecSize, MinGB: 1, MaxGB: 10},
		{Name: "Lang", Implementation: indexer.SpecLanguage, Value: "French", ExceptLanguage: true},
	}
	if !f.IncludeCustomFormatWhenRenaming || !reflect.DeepEqual(f.Specifications, want) {
		t.Fatalf("decoded = %#v", f)
	}
	again, err := svc.ImportFormats(AppRadarr, []byte(trashSample))
	if err != nil || again[0].ID != f.ID || profileVersion(t, svc) != before {
		t.Errorf("re-import err=%v id %d vs %d version bumped=%v", err, again[0].ID, f.ID, profileVersion(t, svc) != before)
	}
	all, _ := svc.ListFormats()
	if len(all) != 17 {
		t.Errorf("formats after re-import = %d, want 17", len(all))
	}
	// Sonarr numbers differ: source 3 is Web.
	sonarr, err := DecodeArrFormats(AppSonarr, []byte(`{"name":"S","specifications":[{"name":"w","implementation":"SourceSpecification","fields":{"value":3}}]}`))
	if err != nil || sonarr[0].Specifications[0].Value != "webdl" {
		t.Errorf("sonarr source decode = %v %v", sonarr, err)
	}
	for _, app := range []ArrApp{AppRadarr, AppSonarr} {
		if app == AppSonarr {
			f.Specifications = f.Specifications[:4]
		}
		data, err := ToTrashJSON(app, f)
		if err != nil {
			t.Fatal(err)
		}
		back, err := DecodeArrFormats(app, data)
		if err != nil || !reflect.DeepEqual(back[0].Specifications, f.Specifications) {
			t.Errorf("%s round trip = %#v err=%v", app, back, err)
		}
		arr, err := FromArrFormat(app, ToArrFormat(app, f))
		if err != nil || !reflect.DeepEqual(arr.Specifications, f.Specifications) {
			t.Errorf("%s arr round trip = %#v err=%v", app, arr, err)
		}
	}
	for _, bad := range []string{`not json`, `[]`, `{"name":"x","specifications":[{"name":"q","implementation":"Nope","fields":{"value":1}}]}`} {
		if _, err := svc.ImportFormats(AppRadarr, []byte(bad)); err == nil {
			t.Errorf("import %q succeeded", bad)
		}
	}
	if len(ArrFormatSchema(AppRadarr)) == 0 || len(ArrFormatSchema(AppSonarr)) == 0 {
		t.Error("empty schema")
	}
}

func TestQualityDefinitionsOverrideAndVersion(t *testing.T) {
	svc := newFormatService(t)
	defs, err := svc.ListQualityDefinitions()
	if err != nil || len(defs) != len(Qualities) {
		t.Fatalf("defs %d err %v", len(defs), err)
	}
	before := profileVersion(t, svc)
	if err := svc.UpdateQualityDefinitions(defs); err != nil || profileVersion(t, svc) != before {
		t.Fatalf("no-op update err=%v bumped=%v", err, profileVersion(t, svc) != before)
	}
	d := defs[len(defs)-1]
	d.MaxSize = d.PreferredSize + 100
	if err := svc.UpdateQualityDefinitions([]QualityDefinition{d}); err != nil || profileVersion(t, svc) != before+1 {
		t.Fatalf("update err=%v version=%d", err, profileVersion(t, svc))
	}
	p, _ := svc.Get(1)
	if p.QualitySizes[d.Quality.ID].Max != d.MaxSize {
		t.Errorf("profile sizes not loaded: %v", p.QualitySizes[d.Quality.ID])
	}
	d.MinSize = d.PreferredSize + 1
	if err := svc.UpdateQualityDefinitions([]QualityDefinition{d}); err == nil {
		t.Error("min above preferred accepted")
	}
	d.MinSize, d.MaxSize = -1, 0
	if err := svc.UpdateQualityDefinitions([]QualityDefinition{d}); err == nil {
		t.Error("negative size accepted")
	}
	if err := svc.UpdateQualityDefinitions([]QualityDefinition{{Quality: Quality{ID: 999}}}); err == nil {
		t.Error("unknown quality accepted")
	}
}

func TestEvaluateUpgradeFormatScore(t *testing.T) {
	svc := newFormatService(t)
	p, _ := svc.Get(1)
	p.CutoffFormatScore = 150
	current := &InstalledVersion{QualityID: 10, ParsedEvidence: []byte(`{"RawTitle":"Movie.2020.1080p.BluRay.x264-GRP"}`)}
	cand := func(title string) parser.ParsedRelease { return *parser.Parse(title) }
	d := EvaluateUpgrade(p, current, 10, cand("Movie.2020.REPACK.1080p.BluRay.x264-GRP"), indexer.FormatInput{})
	if !d.Wanted || d.Reason != "format_upgrade" {
		t.Errorf("repack decision = %+v", d)
	}
	if d := EvaluateUpgrade(p, current, 10, cand("Movie.2020.1080p.BluRay.x264-OTHER"), indexer.FormatInput{}); d.Wanted {
		t.Errorf("equal score upgraded: %+v", d)
	}
	atCutoff := &InstalledVersion{QualityID: 10, ParsedEvidence: []byte(`{"RawTitle":"Movie.2020.REPACK3.1080p.BluRay.x264-GRP"}`)}
	if d := EvaluateUpgrade(p, atCutoff, 10, cand("Movie.2020.REPACK3.PROPER.1080p.BluRay.x264-GRP"), indexer.FormatInput{}); d.Wanted {
		t.Errorf("upgraded past cutoff score: %+v", d)
	}
	p.CutoffFormatScore = 0
	if d := EvaluateUpgrade(p, current, 10, cand("Movie.2020.REPACK.1080p.BluRay.x264-GRP"), indexer.FormatInput{}); d.Wanted {
		t.Errorf("upgraded with cutoff score 0: %+v", d)
	}
}

func TestEvaluateUpgradeFormatScoreUsesCandidateEvidence(t *testing.T) {
	compiled, err := indexer.CompileFormat(indexer.CustomFormat{Name: "Big", Specifications: []indexer.FormatSpecification{{Implementation: indexer.SpecSize, MinGB: 10}}})
	if err != nil {
		t.Fatal(err)
	}
	p := &QualityProfile{UpgradeAllowed: true, CutoffFormatScore: 100, Items: ProfileItems{{QualityID: 10, Allowed: true}}, Formats: []indexer.ScoredFormat{{Format: compiled, Score: 50}}}
	current := &InstalledVersion{QualityID: 10, ParsedEvidence: []byte(`{"RawTitle":"Movie.2020.1080p.BluRay.x264-GRP"}`)}
	candidate := *parser.Parse("Movie.2020.1080p.BluRay.x264-OTHER")
	if d := EvaluateUpgrade(p, current, 10, candidate, indexer.FormatInput{}); d.Wanted {
		t.Errorf("unknown size upgraded: %+v", d)
	}
	if d := EvaluateUpgrade(p, current, 10, candidate, indexer.FormatInput{SizeBytes: 20 << 30}); !d.Wanted || d.Reason != "format_upgrade" {
		t.Errorf("size evidence ignored: %+v", d)
	}
}

func TestUpdateFormatIgnoresStoredJSONLayout(t *testing.T) {
	svc := newFormatService(t)
	f := indexer.CustomFormat{Name: "Layout", Specifications: []indexer.FormatSpecification{{Implementation: indexer.SpecReleaseTitle, Value: "x"}}}
	if err := svc.CreateFormat(&f); err != nil {
		t.Fatal(err)
	}
	stored := `[ {"value":"x", "implementation":"ReleaseTitleSpecification", "name":"", "negate":false, "required":false} ]`
	if _, err := svc.repo.db.Exec(`UPDATE custom_formats SET specifications = ? WHERE id = ?`, stored, f.ID); err != nil {
		t.Fatal(err)
	}
	before := profileVersion(t, svc)
	if err := svc.UpdateFormat(&f); err != nil || profileVersion(t, svc) != before {
		t.Fatalf("unchanged update err=%v version %d -> %d", err, before, profileVersion(t, svc))
	}
	f.Specifications[0].Value = "y"
	if err := svc.UpdateFormat(&f); err != nil || profileVersion(t, svc) != before+1 {
		t.Fatalf("changed update err=%v version %d -> %d", err, before, profileVersion(t, svc))
	}
}
