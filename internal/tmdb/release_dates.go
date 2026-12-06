package tmdb

import (
	"slices"
	"time"
)

// TMDb release types, see https://developer.themoviedb.org/reference/movie-release-dates.
const (
	releaseTypeLimited    = 2
	releaseTypeTheatrical = 3
	releaseTypeDigital    = 4
	releaseTypePhysical   = 5
)

// InCinemasDate is the earliest limited or theatrical release in any country,
// falling back to the primary release_date.
func (d *MovieDetails) InCinemasDate() time.Time {
	if t := d.earliestRelease(releaseTypeLimited, releaseTypeTheatrical); !t.IsZero() {
		return t
	}
	t, _ := time.Parse("2006-01-02", d.ReleaseDate)
	return t
}

func (d *MovieDetails) DigitalReleaseDate() time.Time {
	return d.earliestRelease(releaseTypeDigital)
}

func (d *MovieDetails) PhysicalReleaseDate() time.Time {
	return d.earliestRelease(releaseTypePhysical)
}

// earliestRelease returns the zero time when no country lists a parsable date of the given types.
func (d *MovieDetails) earliestRelease(types ...int) time.Time {
	var earliest time.Time
	for _, country := range d.ReleaseDates.Results {
		for _, release := range country.ReleaseDates {
			t, err := time.Parse(time.RFC3339, release.ReleaseDate)
			if !slices.Contains(types, release.Type) || err != nil {
				continue
			}
			if t = t.UTC(); earliest.IsZero() || t.Before(earliest) {
				earliest = t
			}
		}
	}
	return earliest
}
