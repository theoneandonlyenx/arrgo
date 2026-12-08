package apikeys

import (
	"net/http"
	"strings"
)

// Credential returns the first API key credential present on the request:
// X-Api-Key, then ?apikey=, then Authorization: Bearer. It returns false when
// none is present. A present but wrong credential never falls through.
func Credential(r *http.Request) (string, bool) {
	if value := strings.TrimSpace(r.Header.Get("X-Api-Key")); value != "" {
		return value, true
	}
	if value := strings.TrimSpace(r.URL.Query().Get("apikey")); value != "" {
		return value, true
	}
	if header := strings.TrimSpace(r.Header.Get("Authorization")); header != "" {
		const prefix = "bearer "
		if strings.HasPrefix(strings.ToLower(header), prefix) {
			if token := strings.TrimSpace(header[len(prefix):]); token != "" {
				return token, true
			}
			// A present Bearer header with no token is still a credential
			// attempt, so it must fail rather than fall through.
			return "", true
		}
	}
	return "", false
}
