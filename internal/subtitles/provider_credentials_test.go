package subtitles

import (
	"context"
	"errors"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

func credentialService(t *testing.T) (*Service, *Repository) {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	repo := NewRepository(db.DB)
	return NewService(repo), repo
}

func TestSaveProviderKeepsStoredCredentialsWhenBlank(t *testing.T) {
	s, repo := credentialService(t)
	provider := ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true, APIKey: "first-key", Username: "operator", Password: "first-pass"}
	if err := s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	if provider.APIKey != "" || provider.Username != "" || provider.Password != "" {
		t.Fatalf("save must blank the secrets on the returned config, got %+v", provider)
	}
	blank := ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err := s.SaveProvider(&blank); err != nil {
		t.Fatal(err)
	}
	stored, err := repo.ProviderCredentials(provider.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.APIKey != "first-key" || stored.Username != "operator" || stored.Password != "first-pass" {
		t.Fatalf("blank save must preserve stored credentials, got %+v", stored)
	}
	if !blank.HasCredentials {
		t.Fatal("preserved credentials must report hasCredentials")
	}
	replacement := ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true, APIKey: "second-key", Username: "other", Password: "second-pass"}
	if err := s.SaveProvider(&replacement); err != nil {
		t.Fatal(err)
	}
	stored, err = repo.ProviderCredentials(provider.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.APIKey != "second-key" || stored.Username != "other" || stored.Password != "second-pass" {
		t.Fatalf("new credentials must replace the stored ones, got %+v", stored)
	}
}

func TestListProvidersReportsCredentialsWithoutSecrets(t *testing.T) {
	s, _ := credentialService(t)
	configured := ProviderConfig{Name: "Configured", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true, APIKey: "live-key", Username: "operator", Password: "live-pass"}
	if err := s.SaveProvider(&configured); err != nil {
		t.Fatal(err)
	}
	bare := ProviderConfig{Name: "Bare", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err := s.SaveProvider(&bare); err != nil {
		t.Fatal(err)
	}
	providers, err := s.Providers()
	if err != nil {
		t.Fatal(err)
	}
	if len(providers) != 2 {
		t.Fatalf("expected two providers, got %d", len(providers))
	}
	for _, p := range providers {
		if p.APIKey != "" || p.Username != "" || p.Password != "" {
			t.Fatalf("listing leaked secrets for %s: %+v", p.Name, p)
		}
		if p.HasCredentials != (p.Name == "Configured") {
			t.Fatalf("hasCredentials=%v for %s", p.HasCredentials, p.Name)
		}
	}
}

func TestReloadProvidersAttachesOnlyStoredCredentials(t *testing.T) {
	s, repo := credentialService(t)
	configured := ProviderConfig{Name: "Configured", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true, APIKey: "live-key"}
	if err := s.SaveProvider(&configured); err != nil {
		t.Fatal(err)
	}
	bare := ProviderConfig{Name: "Bare", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err := s.SaveProvider(&bare); err != nil {
		t.Fatal(err)
	}
	restarted := NewService(repo)
	if err := restarted.ReloadProviders(); err != nil {
		t.Fatal(err)
	}
	client, ok := restarted.providers[configured.ID].(*OpenSubtitles)
	if !ok || client.APIKey != "live-key" {
		t.Fatalf("configured provider must be attached with its stored key, got %#v", restarted.providers[configured.ID])
	}
	if _, err := restarted.TestProvider(context.Background(), bare.ID); !errors.Is(err, ErrProviderCredentials) {
		t.Fatalf("provider without credentials must stay detached, got %v", err)
	}
}

func TestSaveProviderSwapsAttachedClient(t *testing.T) {
	s, _ := credentialService(t)
	provider := ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true, APIKey: "first-key"}
	if err := s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	if client, ok := s.providers[provider.ID].(*OpenSubtitles); !ok || client.APIKey != "first-key" {
		t.Fatalf("first save must attach the live client, got %#v", s.providers[provider.ID])
	}
	rotated := ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true, APIKey: "second-key"}
	if err := s.SaveProvider(&rotated); err != nil {
		t.Fatal(err)
	}
	client, ok := s.providers[provider.ID].(*OpenSubtitles)
	if !ok || client.APIKey != "second-key" {
		t.Fatalf("rotated credentials must swap the attached client, got %#v", s.providers[provider.ID])
	}
}
