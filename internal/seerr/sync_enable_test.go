package seerr

import "testing"

func TestMatchesArrGoServerRecognizesCompatibilityAliases(t *testing.T) {
	tests := []struct {
		name, hostname, serverName, alias string
		port                              int
		want                              bool
	}{
		{name: "radarr alias", hostname: "radarr", alias: "radarr", port: 8090, want: true},
		{name: "sonarr alias", hostname: "sonarr", alias: "sonarr", port: 8090, want: true},
		{name: "legacy arrgo name", hostname: "other", serverName: "arrgo", alias: "radarr", port: 8090, want: true},
		{name: "wrong alias", hostname: "sonarr", alias: "radarr", port: 8090, want: false},
		{name: "wrong port", hostname: "radarr", alias: "radarr", port: 8080, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := matchesArrGoServer(tt.hostname, tt.serverName, "container-id", tt.alias, tt.port, 8090); got != tt.want {
				t.Fatalf("matchesArrGoServer() = %v, want %v", got, tt.want)
			}
		})
	}
}
