package indexer

import (
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
)

func TestDefaultForShipsBundledKinds(t *testing.T) {
	withEndpoint := map[string]string{
		"bitsearch":       "https://bitsearch.eu",
		"torrentdownload": "https://www.torrentdownloads.pro",
	}
	for kind, wantURL := range withEndpoint {
		def, ok := DefaultFor(kind)
		if !ok {
			t.Fatalf("DefaultFor(%q) missing", kind)
		}
		if def.Name == "" || def.BaseURL != wantURL {
			t.Fatalf("DefaultFor(%q) = %+v, want shipped name and endpoint %q", kind, def, wantURL)
		}
	}
	def, ok := DefaultFor("eztv")
	if !ok {
		t.Fatalf("DefaultFor(eztv) missing")
	}
	if def.Name == "" || def.BaseURL != "" {
		t.Fatalf("DefaultFor(eztv) = %+v, want name without a bundled endpoint", def)
	}
}

func TestDefaultForTorznabHasNoEndpoint(t *testing.T) {
	def, ok := DefaultFor("torznab")
	if !ok {
		t.Fatalf("DefaultFor(torznab) missing")
	}
	if def.BaseURL != "" {
		t.Fatalf("torznab default endpoint = %q, want empty (operator-supplied)", def.BaseURL)
	}
}

func TestDefaultForUnknownKind(t *testing.T) {
	if _, ok := DefaultFor("nope"); ok {
		t.Fatal("DefaultFor(unknown) must not report a default")
	}
}

func TestConfigurationsFromYAMLAppliesShippedDefaults(t *testing.T) {
	configurations := ConfigurationsFromYAML(config.IndexersConfig{})
	if len(configurations) != 2 {
		t.Fatalf("configurations = %d, want 2 bundled indexers with endpoints", len(configurations))
	}
	for _, configuration := range configurations {
		if configuration.BaseURL == "" {
			t.Fatalf("kind %s seeded without an endpoint", configuration.Kind)
		}
		if configuration.Name == "" {
			t.Fatalf("kind %s seeded without a name", configuration.Kind)
		}
	}
}

func TestConfigurationsFromYAMLHonoursConfigFileEndpoint(t *testing.T) {
	settings := config.IndexersConfig{BitSearch: config.IndexerConfig{BaseURL: "https://bitsearch.example"}}
	configurations := ConfigurationsFromYAML(settings)
	if len(configurations) != 2 {
		t.Fatalf("configurations = %d, want 2", len(configurations))
	}
	for _, configuration := range configurations {
		if configuration.Kind == "bitsearch" && configuration.BaseURL != "https://bitsearch.example" {
			t.Fatalf("bitsearch endpoint = %q, want config-file override", configuration.BaseURL)
		}
		if configuration.Kind == "torrentdownload" && configuration.BaseURL != "https://www.torrentdownloads.pro" {
			t.Fatalf("torrentdownload endpoint = %q, want shipped default", configuration.BaseURL)
		}
	}
}
