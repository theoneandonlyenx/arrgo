package quality

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

type ArrApp string

const (
	AppRadarr ArrApp = "radarr"
	AppSonarr ArrApp = "sonarr"
)

type ArrField struct {
	Order         int               `json:"order"`
	Name          string            `json:"name"`
	Label         string            `json:"label,omitempty"`
	Value         any               `json:"value"`
	Type          string            `json:"type,omitempty"`
	SelectOptions []ArrSelectOption `json:"selectOptions,omitempty"`
}

type ArrSelectOption struct {
	Value int    `json:"value"`
	Name  string `json:"name"`
	Order int    `json:"order"`
}

type ArrSpecification struct {
	Name               string     `json:"name"`
	Implementation     string     `json:"implementation"`
	ImplementationName string     `json:"implementationName,omitempty"`
	InfoLink           string     `json:"infoLink,omitempty"`
	Negate             bool       `json:"negate"`
	Required           bool       `json:"required"`
	Fields             []ArrField `json:"fields"`
}

type ArrFormat struct {
	ID                              int                `json:"id,omitempty"`
	Name                            string             `json:"name"`
	IncludeCustomFormatWhenRenaming bool               `json:"includeCustomFormatWhenRenaming"`
	Specifications                  []ArrSpecification `json:"specifications"`
}

// arrEnum maps an app's enum number to the canonical value and the label the app shows for it.
type arrEnum struct {
	num       int
	canonical string
	label     string
}

var (
	radarrSources = []arrEnum{{1, "cam", "CAM"}, {2, "telesync", "TELESYNC"}, {3, "telecine", "TELECINE"},
		{4, "workprint", "WORKPRINT"}, {5, "dvd", "DVD"}, {6, "tv", "TV"}, {7, "webdl", "WEBDL"},
		{8, "webrip", "WEBRIP"}, {9, "bluray", "BLURAY"}}
	sonarrSources = []arrEnum{{1, "tv", "Television"}, {2, "tvraw", "TelevisionRaw"}, {3, "webdl", "Web"},
		{4, "webrip", "WebRip"}, {5, "dvd", "DVD"}, {6, "bluray", "Bluray"}, {7, "blurayraw", "BlurayRaw"}}
	resolutions = []arrEnum{{360, "360", "R360p"}, {480, "480", "R480p"}, {540, "540", "R540p"},
		{576, "576", "R576p"}, {720, "720", "R720p"}, {1080, "1080", "R1080p"}, {2160, "2160", "R2160p"}}
	qualityModifiers = []arrEnum{{1, "regional", "REGIONAL"}, {2, "screener", "SCREENER"}, {3, "rawhd", "RAWHD"},
		{4, "brdisk", "BRDISK"}, {5, "remux", "REMUX"}}
	releaseTypes = []arrEnum{{1, "single_episode", "Single Episode"}, {2, "multi_episode", "Multi-Episode"},
		{3, "season_pack", "Season Pack"}}
	radarrFlags = []arrEnum{{1, "freeleech", "G_Freeleech"}, {2, "halfleech", "G_Halfleech"},
		{4, "doubleupload", "G_DoubleUpload"}, {8, "golden", "PTP_Golden"}, {16, "approved", "PTP_Approved"},
		{32, "internal", "G_Internal"}, {128, "scene", "G_Scene"}, {256, "freeleech75", "G_Freeleech75"},
		{512, "freeleech25", "G_Freeleech25"}, {2048, "nuked", "Nuked"}}
	sonarrFlags = []arrEnum{{1, "freeleech", "Freeleech"}, {2, "halfleech", "Halfleech"},
		{4, "doubleupload", "DoubleUpload"}, {8, "internal", "Internal"}, {16, "scene", "Scene"},
		{32, "freeleech75", "Freeleech75"}, {64, "freeleech25", "Freeleech25"}, {128, "nuked", "Nuked"}}
	languages = languageEnum()
)

func languageEnum() []arrEnum {
	names := []string{"English", "French", "Spanish", "German", "Italian", "Danish", "Dutch", "Japanese",
		"Icelandic", "Chinese", "Russian", "Polish", "Vietnamese", "Swedish", "Norwegian", "Finnish", "Turkish",
		"Portuguese", "Flemish", "Greek", "Korean", "Hungarian", "Hebrew", "Lithuanian", "Czech", "Hindi",
		"Romanian", "Thai", "Bulgarian", "Portuguese (Brazil)", "Arabic", "Ukrainian", "Persian", "Bengali",
		"Slovak", "Latvian", "Spanish (Latino)", "Catalan"}
	enum := []arrEnum{{-2, "Original", "Original"}, {-1, "Any", "Any"}}
	for i, name := range names {
		enum = append(enum, arrEnum{i + 1, name, name})
	}
	return enum
}

func enumFor(app ArrApp, implementation string) []arrEnum {
	switch implementation {
	case indexer.SpecSource:
		if app == AppSonarr {
			return sonarrSources
		}
		return radarrSources
	case indexer.SpecResolution:
		return resolutions
	case indexer.SpecLanguage:
		return languages
	case indexer.SpecIndexerFlag:
		if app == AppSonarr {
			return sonarrFlags
		}
		return radarrFlags
	case indexer.SpecQualityModifier:
		return qualityModifiers
	case indexer.SpecReleaseType:
		return releaseTypes
	}
	return nil
}

type arrImplementation struct {
	implementation string
	label          string
	valueLabel     string
	apps           []ArrApp
}

var arrImplementations = []arrImplementation{
	{indexer.SpecReleaseTitle, "Release Title", "Regular Expression", []ArrApp{AppRadarr, AppSonarr}},
	{indexer.SpecEdition, "Edition", "Regular Expression", []ArrApp{AppRadarr}},
	{indexer.SpecLanguage, "Language", "Language", []ArrApp{AppRadarr, AppSonarr}},
	{indexer.SpecIndexerFlag, "Indexer Flag", "Flag", []ArrApp{AppRadarr, AppSonarr}},
	{indexer.SpecSource, "Source", "Source", []ArrApp{AppRadarr, AppSonarr}},
	{indexer.SpecResolution, "Resolution", "Resolution", []ArrApp{AppRadarr, AppSonarr}},
	{indexer.SpecQualityModifier, "Quality Modifier", "Quality Modifier", []ArrApp{AppRadarr}},
	{indexer.SpecReleaseGroup, "Release Group", "Regular Expression", []ArrApp{AppRadarr, AppSonarr}},
	{indexer.SpecSize, "Size", "", []ArrApp{AppRadarr, AppSonarr}},
	{indexer.SpecReleaseType, "Release Type", "Release Type", []ArrApp{AppSonarr}},
}

func lookupImplementation(name string) (arrImplementation, bool) {
	for _, impl := range arrImplementations {
		if impl.implementation == name {
			return impl, true
		}
	}
	return arrImplementation{}, false
}

// templateFields returns the fields an app shows for an implementation, with empty values.
func templateFields(app ArrApp, impl arrImplementation) []ArrField {
	switch impl.implementation {
	case indexer.SpecReleaseTitle, indexer.SpecEdition, indexer.SpecReleaseGroup:
		return []ArrField{{Name: "value", Label: impl.valueLabel, Value: "", Type: "textbox"}}
	case indexer.SpecSize:
		return []ArrField{
			{Order: 0, Name: "min", Label: "Minimum Size", Value: 0, Type: "number"},
			{Order: 1, Name: "max", Label: "Maximum Size", Value: 0, Type: "number"},
		}
	}
	enum := enumFor(app, impl.implementation)
	options := make([]ArrSelectOption, len(enum))
	for i, e := range enum {
		options[i] = ArrSelectOption{Value: e.num, Name: e.label, Order: i}
	}
	fields := []ArrField{{Name: "value", Label: impl.valueLabel, Value: 0, Type: "select", SelectOptions: options}}
	if impl.implementation == indexer.SpecLanguage {
		fields = append(fields, ArrField{Order: 1, Name: "exceptLanguage", Label: "Except Language", Value: false, Type: "checkbox"})
	}
	return fields
}

// ArrFormatSchema is what /customformat/schema returns: one empty specification per implementation the app has.
func ArrFormatSchema(app ArrApp) []ArrSpecification {
	var specs []ArrSpecification
	for _, impl := range arrImplementations {
		for _, a := range impl.apps {
			if a == app {
				specs = append(specs, ArrSpecification{Implementation: impl.implementation, ImplementationName: impl.label, Fields: templateFields(app, impl)})
			}
		}
	}
	return specs
}

func ToArrFormat(app ArrApp, f indexer.CustomFormat) ArrFormat {
	out := ArrFormat{ID: f.ID, Name: f.Name, IncludeCustomFormatWhenRenaming: f.IncludeCustomFormatWhenRenaming, Specifications: []ArrSpecification{}}
	for _, spec := range f.Specifications {
		impl, _ := lookupImplementation(spec.Implementation)
		fields := templateFields(app, impl)
		for i := range fields {
			switch fields[i].Name {
			case "min":
				fields[i].Value = spec.MinGB
			case "max":
				fields[i].Value = spec.MaxGB
			case "exceptLanguage":
				fields[i].Value = spec.ExceptLanguage
			case "value":
				fields[i].Value = spec.Value
				for _, e := range enumFor(app, spec.Implementation) {
					if e.canonical == spec.Value {
						fields[i].Value = e.num
					}
				}
			}
		}
		out.Specifications = append(out.Specifications, ArrSpecification{
			Name: spec.Name, Implementation: spec.Implementation, ImplementationName: impl.label,
			Negate: spec.Negate, Required: spec.Required, Fields: fields,
		})
	}
	return out
}

func FromArrFormat(app ArrApp, f ArrFormat) (indexer.CustomFormat, error) {
	out := indexer.CustomFormat{ID: f.ID, Name: strings.TrimSpace(f.Name), IncludeCustomFormatWhenRenaming: f.IncludeCustomFormatWhenRenaming, Specifications: []indexer.FormatSpecification{}}
	for _, spec := range f.Specifications {
		values := make(map[string]any, len(spec.Fields))
		for _, field := range spec.Fields {
			values[field.Name] = field.Value
		}
		converted, err := fromArrSpecification(app, spec, values)
		if err != nil {
			return indexer.CustomFormat{}, fmt.Errorf("format %q: %w", out.Name, err)
		}
		out.Specifications = append(out.Specifications, converted)
	}
	return out, nil
}

func fromArrSpecification(app ArrApp, spec ArrSpecification, values map[string]any) (indexer.FormatSpecification, error) {
	out := indexer.FormatSpecification{Name: spec.Name, Implementation: spec.Implementation, Negate: spec.Negate, Required: spec.Required}
	if _, ok := lookupImplementation(spec.Implementation); !ok {
		return out, fmt.Errorf("specification %q: unknown implementation %q", spec.Name, spec.Implementation)
	}
	switch spec.Implementation {
	case indexer.SpecReleaseTitle, indexer.SpecEdition, indexer.SpecReleaseGroup:
		s, ok := values["value"].(string)
		if !ok {
			return out, fmt.Errorf("specification %q: value must be a string", spec.Name)
		}
		out.Value = s
		return out, nil
	case indexer.SpecSize:
		var err error
		if out.MinGB, err = number(values["min"]); err != nil {
			return out, fmt.Errorf("specification %q: min: %w", spec.Name, err)
		}
		if out.MaxGB, err = number(values["max"]); err != nil {
			return out, fmt.Errorf("specification %q: max: %w", spec.Name, err)
		}
		return out, nil
	}
	n, err := number(values["value"])
	if err != nil {
		return out, fmt.Errorf("specification %q: value: %w", spec.Name, err)
	}
	for _, e := range enumFor(app, spec.Implementation) {
		if float64(e.num) == n {
			out.Value = e.canonical
		}
	}
	if out.Value == "" {
		return out, fmt.Errorf("specification %q: unknown %s value %v", spec.Name, spec.Implementation, n)
	}
	if except, ok := values["exceptLanguage"].(bool); ok {
		out.ExceptLanguage = except
	}
	return out, nil
}

func number(v any) (float64, error) {
	switch n := v.(type) {
	case nil:
		return 0, nil
	case float64:
		return n, nil
	case int:
		return float64(n), nil
	case string:
		return strconv.ParseFloat(strings.TrimSpace(n), 64)
	}
	return 0, fmt.Errorf("not a number: %v", v)
}

// wireFormat accepts both the API shape (fields as [{name, value}]) and the TRaSH file shape (fields as an
// object); trash_id and trash_scores are ignored by omission.
type wireFormat struct {
	ID                              int    `json:"id"`
	Name                            string `json:"name"`
	IncludeCustomFormatWhenRenaming bool   `json:"includeCustomFormatWhenRenaming"`
	Specifications                  []struct {
		Name           string          `json:"name"`
		Implementation string          `json:"implementation"`
		Negate         bool            `json:"negate"`
		Required       bool            `json:"required"`
		Fields         json.RawMessage `json:"fields"`
	} `json:"specifications"`
}

func DecodeArrFormats(app ArrApp, data []byte) ([]indexer.CustomFormat, error) {
	data = bytes.TrimSpace(data)
	var wires []wireFormat
	if bytes.HasPrefix(data, []byte("[")) {
		if err := json.Unmarshal(data, &wires); err != nil {
			return nil, fmt.Errorf("decode custom formats: %w", err)
		}
	} else {
		var one wireFormat
		if err := json.Unmarshal(data, &one); err != nil {
			return nil, fmt.Errorf("decode custom format: %w", err)
		}
		wires = []wireFormat{one}
	}
	formats := make([]indexer.CustomFormat, 0, len(wires))
	for _, w := range wires {
		arr := ArrFormat{ID: w.ID, Name: w.Name, IncludeCustomFormatWhenRenaming: w.IncludeCustomFormatWhenRenaming}
		for _, spec := range w.Specifications {
			fields, err := decodeFields(spec.Fields)
			if err != nil {
				return nil, fmt.Errorf("format %q specification %q: %w", w.Name, spec.Name, err)
			}
			arr.Specifications = append(arr.Specifications, ArrSpecification{Name: spec.Name, Implementation: spec.Implementation, Negate: spec.Negate, Required: spec.Required, Fields: fields})
		}
		f, err := FromArrFormat(app, arr)
		if err != nil {
			return nil, err
		}
		formats = append(formats, f)
	}
	return formats, nil
}

func decodeFields(raw json.RawMessage) ([]ArrField, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	if raw[0] == '[' {
		var fields []ArrField
		if err := json.Unmarshal(raw, &fields); err != nil {
			return nil, fmt.Errorf("decode fields: %w", err)
		}
		return fields, nil
	}
	var object map[string]any
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, fmt.Errorf("decode fields: %w", err)
	}
	fields := make([]ArrField, 0, len(object))
	for name, value := range object {
		fields = append(fields, ArrField{Name: name, Value: value})
	}
	return fields, nil
}

type trashSpecification struct {
	Name           string         `json:"name"`
	Implementation string         `json:"implementation"`
	Negate         bool           `json:"negate"`
	Required       bool           `json:"required"`
	Fields         map[string]any `json:"fields"`
}

type trashFormat struct {
	Name                            string               `json:"name"`
	IncludeCustomFormatWhenRenaming bool                 `json:"includeCustomFormatWhenRenaming"`
	Specifications                  []trashSpecification `json:"specifications"`
}

func ToTrashJSON(app ArrApp, f indexer.CustomFormat) ([]byte, error) {
	arr := ToArrFormat(app, f)
	out := trashFormat{Name: arr.Name, IncludeCustomFormatWhenRenaming: arr.IncludeCustomFormatWhenRenaming, Specifications: []trashSpecification{}}
	for _, spec := range arr.Specifications {
		fields := make(map[string]any, len(spec.Fields))
		for _, field := range spec.Fields {
			if field.Name == "exceptLanguage" && field.Value == false {
				continue
			}
			fields[field.Name] = field.Value
		}
		out.Specifications = append(out.Specifications, trashSpecification{Name: spec.Name, Implementation: spec.Implementation, Negate: spec.Negate, Required: spec.Required, Fields: fields})
	}
	return json.MarshalIndent(out, "", "  ")
}
