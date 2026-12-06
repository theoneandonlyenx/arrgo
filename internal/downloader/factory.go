package downloader

import "fmt"

const (
	ClientQBittorrent  = "qbittorrent"
	ClientTransmission = "transmission"
	ClientDeluge       = "deluge"
)

// ClientNeedsSecret reports whether a client type refuses to connect without
// a secret. Transmission's RPC password is optional.
func ClientNeedsSecret(clientType string) bool { return clientType != ClientTransmission }

// NewClient builds the adapter for clientType. Like the adapters themselves it
// never contacts the server.
func NewClient(clientType, host, username, secret string) (Client, error) {
	// Each case checks err itself so a failed constructor never yields a
	// non-nil Client holding a nil pointer.
	switch clientType {
	case ClientQBittorrent, "":
		c, err := NewQBittorrentClient(host, secret)
		if err != nil {
			return nil, err
		}
		return c, nil
	case ClientTransmission:
		c, err := NewTransmissionClient(host, username, secret)
		if err != nil {
			return nil, err
		}
		return c, nil
	case ClientDeluge:
		c, err := NewDelugeClient(host, secret)
		if err != nil {
			return nil, err
		}
		return c, nil
	default:
		return nil, fmt.Errorf("unknown download client type %q", clientType)
	}
}
