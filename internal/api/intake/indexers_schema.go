package intake

import (
	"encoding/json"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

// The Arr-side indexer resource. Shapes follow
// Radarr develop@9deb1d9 src/Radarr.Api.V3/{ProviderResource.cs,Indexers/IndexerResource.cs},
// src/Radarr.Http/ClientSchema/Field.cs, and the Sonarr develop@03f822c equivalents.
type indexerResource struct {
	ID                      int64          `json:"id"`
	Name                    string         `json:"name"`
	Fields                  []indexerField `json:"fields"`
	ImplementationName      string         `json:"implementationName"`
	Implementation          string         `json:"implementation"`
	ConfigContract          string         `json:"configContract"`
	InfoLink                string         `json:"infoLink"`
	Tags                    []int          `json:"tags"`
	EnableRss               bool           `json:"enableRss"`
	EnableAutomaticSearch   bool           `json:"enableAutomaticSearch"`
	EnableInteractiveSearch bool           `json:"enableInteractiveSearch"`
	SupportsRss             bool           `json:"supportsRss"`
	SupportsSearch          bool           `json:"supportsSearch"`
	Protocol                string         `json:"protocol"`
	Priority                int            `json:"priority"`
	DownloadClientID        int            `json:"downloadClientId"`
}

type indexerField struct {
	Order                       int             `json:"order"`
	Name                        string          `json:"name"`
	Label                       string          `json:"label"`
	Unit                        string          `json:"unit,omitempty"`
	Value                       json.RawMessage `json:"value"`
	Type                        string          `json:"type"`
	Advanced                    bool            `json:"advanced"`
	SelectOptionsProviderAction string          `json:"selectOptionsProviderAction,omitempty"`
	Privacy                     string          `json:"privacy"`
	IsFloat                     bool            `json:"isFloat"`
}

// arrIndexerState is what indexer_configurations.arr_resource keeps: the
// resource as Prowlarr last sent it, minus the API key, which lives only in
// the secret column.
type arrIndexerState struct {
	Name                    string                     `json:"name"`
	EnableRss               bool                       `json:"enableRss"`
	EnableAutomaticSearch   bool                       `json:"enableAutomaticSearch"`
	EnableInteractiveSearch bool                       `json:"enableInteractiveSearch"`
	Priority                int                        `json:"priority"`
	Tags                    []int                      `json:"tags"`
	DownloadClientID        int                        `json:"downloadClientId"`
	Fields                  map[string]json.RawMessage `json:"fields"`
}

// maskedAPIKey is how Radarr and Sonarr echo a stored ApiKey-privacy field
// (Radarr.Http/ClientSchema/SchemaBuilder.cs PRIVATE_VALUE); posting it back
// keeps the stored key.
const maskedAPIKey = "********"

type fieldSpec struct {
	name, label, kind, value string
	advanced, isFloat        bool
	unit, selectAction       string
	apps                     []App
	torrentOnly              bool
}

// fieldSpecs lists NewznabSettings, TorznabSettings and SeedCriteriaSettings
// fields in declaration order (Radarr develop@9deb1d9 and Sonarr develop@03f822c
// src/NzbDrone.Core/Indexers/{Newznab/NewznabSettings.cs,Torznab/TorznabSettings.cs,SeedCriteriaSettings.cs}).
// Prowlarr assigns baseUrl, apiPath, apiKey, categories, minimumSeeders and
// seedCriteria.seedRatio/seedTime (plus animeCategories and
// seedCriteria.seasonPackSeedTime for Sonarr) without a null check, so a
// missing one crashes its sync.
var fieldSpecs = []fieldSpec{
	{name: "baseUrl", label: "URL", kind: "textbox", value: "null"},
	{name: "apiPath", label: "API Path", kind: "textbox", value: `"/api"`, advanced: true},
	{name: "apiKey", label: "API Key", kind: "textbox", value: "null"},
	{name: "categories", label: "Categories", kind: "select", selectAction: "newznabCategories"},
	{name: "animeCategories", label: "Anime Categories", kind: "select", value: "[]", selectAction: "newznabCategories", apps: []App{Sonarr}},
	{name: "animeStandardFormatSearch", label: "Anime Standard Format Search", kind: "checkbox", value: "false", apps: []App{Sonarr}},
	{name: "additionalParameters", label: "Additional Parameters", kind: "textbox", value: "null", advanced: true},
	{name: "multiLanguages", label: "Multi Languages", kind: "select", value: "[]", advanced: true},
	{name: "failDownloads", label: "Fail Downloads", kind: "select", value: "[]", advanced: true},
	{name: "removeYear", label: "Remove year from search string", kind: "checkbox", value: "false", advanced: true, apps: []App{Radarr}},
	{name: "minimumSeeders", label: "Minimum Seeders", kind: "number", value: "1", advanced: true, torrentOnly: true},
	{name: "seedCriteria.seedRatio", label: "Seed Ratio", kind: "number", value: "null", isFloat: true, torrentOnly: true},
	{name: "seedCriteria.seedTime", label: "Seed Time", kind: "number", value: "null", unit: "minutes", advanced: true, torrentOnly: true},
	{name: "seedCriteria.seasonPackSeedGoal", label: "Season Pack Seed Goal", kind: "select", value: "0", apps: []App{Sonarr}, torrentOnly: true},
	{name: "seedCriteria.seasonPackSeedRatio", label: "Season Pack Seed Ratio", kind: "number", value: "null", isFloat: true, apps: []App{Sonarr}, torrentOnly: true},
	{name: "seedCriteria.seasonPackSeedTime", label: "Season Pack Seed Time", kind: "number", value: "null", unit: "minutes", apps: []App{Sonarr}, torrentOnly: true},
	{name: "rejectBlocklistedTorrentHashesWhileGrabbing", label: "Reject Blocklisted Torrent Hashes While Grabbing", kind: "checkbox", value: "false", advanced: true, torrentOnly: true},
	{name: "requiredFlags", label: "Required Flags", kind: "select", value: "[]", advanced: true, apps: []App{Radarr}, torrentOnly: true},
	{name: "rejectTorrentFilesWithBlockedExtensionsWhileGrabbing", label: "Reject Torrent Files With Blocked Extensions While Grabbing", kind: "checkbox", value: "false", apps: []App{Sonarr}, torrentOnly: true},
}

// defaultCategories are each app's NewznabSettings default Newznab categories.
var defaultCategories = map[App]string{
	Radarr: "[2000,2010,2020,2030,2040,2045,2050,2060]",
	Sonarr: "[5030,5040]",
}

// schemaFields is the field list for one app and implementation, with
// defaults; values overrides them by field name.
func schemaFields(app App, kind string, values map[string]json.RawMessage) []indexerField {
	fields := make([]indexerField, 0, len(fieldSpecs))
	for _, spec := range fieldSpecs {
		if (spec.torrentOnly && kind != "torznab") || (spec.apps != nil && spec.apps[0] != app) {
			continue
		}
		value := spec.value
		if spec.name == "categories" {
			value = defaultCategories[app]
		}
		privacy := "normal"
		if spec.name == "apiKey" {
			privacy = "apiKey"
		}
		field := indexerField{
			Order: len(fields), Name: spec.name, Label: spec.label, Unit: spec.unit, Value: json.RawMessage(value),
			Type: spec.kind, Advanced: spec.advanced, SelectOptionsProviderAction: spec.selectAction,
			Privacy: privacy, IsFloat: spec.isFloat,
		}
		if stored, ok := values[spec.name]; ok {
			field.Value = stored
		}
		fields = append(fields, field)
	}
	return fields
}

func hasField(app App, kind, name string) bool {
	for _, field := range schemaFields(app, kind, nil) {
		if field.Name == name {
			return true
		}
	}
	return false
}

// implementations maps the Arr implementation name to ArrGo's indexer kind.
var implementations = map[string]string{"Newznab": indexer.KindNewznab, "Torznab": "torznab"}

func implementationOf(kind string) string {
	if kind == indexer.KindNewznab {
		return "Newznab"
	}
	return "Torznab"
}

func newResource(app App, kind string) indexerResource {
	implementation := implementationOf(kind)
	protocol := "torrent"
	if kind == indexer.KindNewznab {
		protocol = "usenet"
	}
	return indexerResource{
		ImplementationName: implementation,
		Implementation:     implementation,
		ConfigContract:     implementation + "Settings",
		InfoLink:           "https://wiki.servarr.com/" + string(app) + "/supported#" + kind,
		Tags:               []int{},
		Protocol:           protocol,
		// ArrGo never searches Newznab and has no RSS sync.
		SupportsSearch: kind == "torznab",
	}
}

func schemaResources(app App) []indexerResource {
	resources := make([]indexerResource, 0, 2)
	for _, kind := range []string{indexer.KindNewznab, "torznab"} {
		resource := newResource(app, kind)
		resource.Fields = schemaFields(app, kind, nil)
		resource.EnableRss, resource.EnableAutomaticSearch, resource.EnableInteractiveSearch = true, true, true
		resource.Priority = 25
		resources = append(resources, resource)
	}
	return resources
}
