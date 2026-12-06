package scrapers

import (
	"net/http"
	"time"
)

// newManagedHTTPClient never follows redirects so adapter credentials cannot
// cross to a server selected by an indexer response.
func newManagedHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
