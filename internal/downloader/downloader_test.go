package downloader

import (
	"testing"
)

func TestHashFromMagnet(t *testing.T) {
	tests := []struct {
		name     string
		magnet   string
		expected string
	}{
		{
			name:     "V1 Hash",
			magnet:   "magnet:?xt=urn:btih:5iee643734e36s53846283526374526374526374&dn=example",
			expected: "5iee643734e36s53846283526374526374526374",
		},
		{
			name:     "V1 Hash Uppercase",
			magnet:   "magnet:?xt=urn:btih:5IEE643734E36S53846283526374526374526374&dn=example",
			expected: "5iee643734e36s53846283526374526374526374",
		},
		{
			name:     "Complex Params",
			magnet:   "magnet:?dn=test&xt=urn:btih:abcdef1234567890abcdef1234567890abcdef12&tr=tracker",
			expected: "abcdef1234567890abcdef1234567890abcdef12",
		},
		{
			name:     "Base32 Hash",
			magnet:   "magnet:?xt=urn:btih:VPWMJ6XCSXXAIPV6TB3N3PTZ5Y3PIVZG&dn=example",
			expected: "abecc4fae295ee043ebe9876ddbe79ee36f45726",
		},
		{
			name:     "No Hash",
			magnet:   "magnet:?dn=test",
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := HashFromMagnet(tt.magnet)
			if got != tt.expected {
				t.Errorf("HashFromMagnet() = %v, want %v", got, tt.expected)
			}
		})
	}
}
