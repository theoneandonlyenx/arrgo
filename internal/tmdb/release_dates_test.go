package tmdb

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClient_GetMovieDetailsReleaseDatesByType(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":1,"title":"Dated","release_date":"2026-03-01","release_dates":{"results":[
			{"iso_3166_1":"US","release_dates":[
				{"release_date":"2026-03-06T00:00:00.000Z","type":3},
				{"release_date":"2026-04-14T00:00:00.000Z","type":4},
				{"release_date":"2026-06-02T00:00:00.000Z","type":5},
				{"release_date":"2026-01-20T00:00:00.000Z","type":1}]},
			{"iso_3166_1":"FR","release_dates":[
				{"release_date":"2026-02-27T00:00:00.000Z","type":2},
				{"release_date":"2026-04-10T00:00:00.000Z","type":4},
				{"release_date":"not a date","type":5}]}]}}`))
	}))
	defer ts.Close()
	c := NewClient("test-key")
	c.SetBaseURL(ts.URL)

	details, err := c.GetMovieDetails(1)
	if err != nil {
		t.Fatal(err)
	}
	day := func(m time.Month, d int) time.Time { return time.Date(2026, m, d, 0, 0, 0, 0, time.UTC) }
	if got := details.InCinemasDate(); !got.Equal(day(2, 27)) {
		t.Errorf("InCinemasDate = %v", got)
	}
	if got := details.DigitalReleaseDate(); !got.Equal(day(4, 10)) {
		t.Errorf("DigitalReleaseDate = %v", got)
	}
	if got := details.PhysicalReleaseDate(); !got.Equal(day(6, 2)) {
		t.Errorf("PhysicalReleaseDate = %v", got)
	}
}

func TestMovieDetailsInCinemasFallsBackToReleaseDate(t *testing.T) {
	details := &MovieDetails{ReleaseDate: "2026-03-01"}
	if got := details.InCinemasDate(); !got.Equal(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("InCinemasDate = %v", got)
	}
	if !details.DigitalReleaseDate().IsZero() || !details.PhysicalReleaseDate().IsZero() || !(&MovieDetails{}).InCinemasDate().IsZero() {
		t.Error("missing dates must be zero")
	}
}
