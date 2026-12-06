package server

type MockSettingsService struct {
	APIKey string
}

func NewMockSettingsService() *MockSettingsService {
	return &MockSettingsService{
		APIKey: "test-api-key-1234567890abcdef",
	}
}

func (m *MockSettingsService) GetAPIKey() (string, error) {
	if m.APIKey == "" {
		m.APIKey = "test-api-key-1234567890abcdef"
	}
	return m.APIKey, nil
}

func (m *MockSettingsService) RegenerateAPIKey() (string, error) {
	m.APIKey = "regenerated-api-key-0987654321fedcba"
	return m.APIKey, nil
}

func (m *MockSettingsService) Get(key string) (string, error) {
	if key == "api_key" {
		return m.GetAPIKey()
	}
	return "", nil
}

func (m *MockSettingsService) Set(key, value string) error {
	if key == "api_key" {
		m.APIKey = value
	}
	return nil
}
