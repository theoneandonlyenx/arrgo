package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNormalizeArrPath(t *testing.T) {
	cases := map[string]string{
		"/api/v3/Command/":          "/api/v3/command",
		"/API/V3/qualityProfile":    "/api/v3/qualityprofile",
		"/sonarr/api/v3/Series/12/": "/sonarr/api/v3/series/12",
		"/radarr/api/v3/movie":      "/radarr/api/v3/movie",
		"/api/admin/Movies/":        "/api/admin/Movies/",
		"/static/App.js":            "/static/App.js",
		"/api/v3extra/Thing":        "/api/v3extra/Thing",
	}
	for in, want := range cases {
		var got string
		h := normalizeArrPath(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.URL.Path }))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, in, nil))
		if got != want {
			t.Errorf("%s -> %s, want %s", in, got, want)
		}
	}
}

func TestIsSonarrHost(t *testing.T) {
	for host, want := range map[string]bool{
		"sonarr": true, "sonarr:8989": true, "Sonarr.example.com": true, "sonarr.lan:443": true,
		"radarr": false, "sonarrx": false, "arrgo": false, "my-sonarr.example.com": false, "": false,
	} {
		if got := isSonarrHost(host); got != want {
			t.Errorf("isSonarrHost(%q) = %v, want %v", host, got, want)
		}
	}
}
