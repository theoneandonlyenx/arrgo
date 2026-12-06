package indexer

import (
	"net/url"
	"strings"
	"time"
)

// Descriptor declares an adapter's supported configuration and categories.
type Descriptor struct {
	Kind           string
	Categories     []string
	RequiresAPIKey bool
	SupportsCookie bool
	Paged          bool
}

// Factory constructs one configured adapter without making a network call.
type Factory func(Configuration) (Indexer, error)

// Registry constructs managed indexer adapters by their persisted kind.
type Registry interface {
	Build(Configuration) (Indexer, error)
}

type registry struct {
	factories map[string]Factory
}

// NewRegistry returns a registry with an immutable copy of the factory map.
func NewRegistry(factories map[string]Factory) Registry {
	registered := make(map[string]Factory, len(factories))
	for kind, factory := range factories {
		registered[kind] = factory
	}
	return &registry{factories: registered}
}

func (r *registry) Build(configuration Configuration) (Indexer, error) {
	if err := ValidateAdapterConfiguration(configuration); err != nil {
		return nil, err
	}
	factory, ok := r.factories[configuration.Kind]
	if !ok || factory == nil {
		return nil, &Error{Kind: ErrKindInvalidConfiguration, Op: "build", Msg: "unsupported indexer kind"}
	}
	adapter, err := factory(configuration)
	if err != nil {
		if KindOf(err) != ErrKindInternal {
			return nil, err
		}
		return nil, &Error{Kind: ErrKindInvalidConfiguration, Op: "build", Msg: "invalid adapter configuration", Err: err}
	}
	return adapter, nil
}

// ValidateAdapterConfiguration guards every factory boundary. It repeats the
// endpoint invariants because factories may be called outside the repository.
func ValidateAdapterConfiguration(configuration Configuration) error {
	baseURL := strings.TrimSpace(configuration.BaseURL)
	endpoint, err := url.Parse(baseURL)
	if baseURL == "" || err != nil || endpoint.Host == "" || endpoint.User != nil || endpoint.RawQuery != "" ||
		endpoint.ForceQuery || endpoint.Fragment != "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") {
		return &Error{Kind: ErrKindInvalidConfiguration, Op: "build", Msg: "invalid indexer endpoint"}
	}
	if strings.TrimSpace(configuration.Kind) == "" || configuration.Timeout <= 0 || configuration.Timeout > 5*time.Minute ||
		configuration.Timeout%time.Millisecond != 0 {
		return &Error{Kind: ErrKindInvalidConfiguration, Op: "build", Msg: "invalid indexer configuration"}
	}
	return nil
}
