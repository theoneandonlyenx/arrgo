package e2e

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestSeerr_FullIntegrationFlow(t *testing.T) {
	ts := SetupTestServer(t)
	defer ts.Close()

	client := NewMockSeerrClient(ts.Server.URL, "test-api-key-12345", t)

	t.Run("Step 1: Test Connection", func(t *testing.T) {
		success, msg := client.TestConnection()
		if !success {
			t.Fatalf("Test connection failed: %s", msg)
		}
	})

	var qualityProfileID int
	t.Run("Step 2: Fetch Quality Profiles", func(t *testing.T) {
		profiles, err := client.GetQualityProfiles()
		if err != nil {
			t.Fatalf("Failed to get quality profiles: %v", err)
		}
		if len(profiles) == 0 {
			t.Fatal("Expected at least one quality profile")
		}

		qualityProfileID = int(profiles[0]["id"].(float64))
	})

	var rootFolder string
	t.Run("Step 3: Fetch Root Folders", func(t *testing.T) {
		folders, err := client.GetRootFolders()
		if err != nil {
			t.Fatalf("Failed to get root folders: %v", err)
		}
		if len(folders) == 0 {
			t.Fatal("Expected at least one root folder")
		}

		rootFolder = folders[0]["path"].(string)
	})

	t.Run("Step 4: Check Existing Movies", func(t *testing.T) {
		_, err := client.GetMovies()
		if err != nil {
			t.Fatalf("Failed to get movies: %v", err)
		}
	})

	var addedMovieID int
	var addedMovie map[string]interface{}
	t.Run("Step 5: Request Movie (with auto-search)", func(t *testing.T) {
		movie, err := client.RequestMovie(
			"The Matrix",
			603,  // TMDb ID
			1999, // Year
			qualityProfileID,
			rootFolder,
			true, // searchForMovie = true
		)
		if err != nil {
			t.Fatalf("Failed to request movie: %v", err)
		}

		addedMovieID = int(movie["id"].(float64))
		if addedMovieID == 0 {
			t.Fatal("Expected movie ID to be set")
		}
		if movie["title"] != "The Matrix" {
			t.Errorf("Expected title 'The Matrix', got '%v'", movie["title"])
		}
		if int(movie["tmdbId"].(float64)) != 603 {
			t.Errorf("Expected TMDb ID 603, got %v", movie["tmdbId"])
		}
		addedMovie = movie
	})

	// Intake schedules durable work instead of grabbing directly.
	t.Run("Step 6: Verify Durable Intake", func(t *testing.T) {
		if len(ts.Downloader.Downloads) != 0 {
			t.Fatal("intake bypassed durable lifecycle and sent a direct download")
		}
		if intentID, ok := movieIntentID(addedMovie); !ok || intentID == 0 {
			t.Fatal("expected durable fulfillment intent on accepted movie")
		}
	})

	t.Run("Step 7: Verify Movie in Library", func(t *testing.T) {
		movieList, err := client.GetMovies()
		if err != nil {
			t.Fatalf("Failed to get movies: %v", err)
		}
		if len(movieList) != 1 {
			t.Fatalf("Expected 1 movie, got %d", len(movieList))
		}

		movie := movieList[0]
		if movie["title"] != "The Matrix" {
			t.Errorf("Expected 'The Matrix', got '%v'", movie["title"])
		}
	})

	t.Run("Step 8: Request Duplicate Movie", func(t *testing.T) {
		movie, err := client.RequestMovie(
			"The Matrix",
			603,
			1999,
			qualityProfileID,
			rootFolder,
			false,
		)
		if err != nil {
			t.Fatalf("Duplicate request should not error: %v", err)
		}

		if int(movie["id"].(float64)) != addedMovieID {
			t.Errorf("Expected same movie ID %d, got %v", addedMovieID, movie["id"])
		}
	})

	t.Run("Step 9: Trigger Manual Search", func(t *testing.T) {
		err := client.TriggerSearch([]int{addedMovieID})
		if err != nil {
			t.Fatalf("Failed to trigger search: %v", err)
		}
		if ts.DurableSearch.Count() != 1 {
			t.Fatalf("durable search calls = %d, want 1", ts.DurableSearch.Count())
		}
	})
}

func TestSeerr_APIKeyAuthentication(t *testing.T) {
	ts := SetupTestServerWithAPIKey(t, "super-secret-api-key")
	defer ts.Close()

	t.Run("Without API Key - Should Fail", func(t *testing.T) {
		client := NewMockSeerrClient(ts.Server.URL, "", t)
		success, _ := client.TestConnection()
		if success {
			t.Error("Expected connection to fail without API key")
		}
	})

	t.Run("With Wrong API Key - Should Fail", func(t *testing.T) {
		client := NewMockSeerrClient(ts.Server.URL, "wrong-key", t)
		success, _ := client.TestConnection()
		if success {
			t.Error("Expected connection to fail with wrong API key")
		}
	})

	t.Run("With Correct API Key - Should Succeed", func(t *testing.T) {
		client := NewMockSeerrClient(ts.Server.URL, "super-secret-api-key", t)
		success, msg := client.TestConnection()
		if !success {
			t.Errorf("Expected connection to succeed with correct API key: %s", msg)
		}
	})
}

func TestSeerr_MultipleMovieRequests(t *testing.T) {
	ts := SetupTestServer(t)
	defer ts.Close()

	client := NewMockSeerrClient(ts.Server.URL, "test-api-key-12345", t)

	testMovies := []struct {
		title  string
		tmdbID int
		year   int
	}{
		{"The Matrix", 603, 1999},
		{"Inception", 27205, 2010},
		{"Interstellar", 157336, 2014},
		{"The Dark Knight", 155, 2008},
	}

	var movieIDs []int

	for _, m := range testMovies {
		movie, err := client.RequestMovie(m.title, m.tmdbID, m.year, 1, "/media/movies", false)
		if err != nil {
			t.Fatalf("Failed to add movie %s: %v", m.title, err)
		}
		movieIDs = append(movieIDs, int(movie["id"].(float64)))
		t.Logf("Added: %s (ID: %v)", m.title, movie["id"])
	}

	movieList, err := client.GetMovies()
	if err != nil {
		t.Fatalf("Failed to get movies: %v", err)
	}

	if len(movieList) != len(testMovies) {
		t.Errorf("Expected %d movies, got %d", len(testMovies), len(movieList))
	}

	err = client.TriggerSearch(movieIDs)
	if err != nil {
		t.Fatalf("Failed to trigger bulk search: %v", err)
	}
	if ts.DurableSearch.Count() != len(movieIDs) {
		t.Fatalf("durable search calls = %d, want %d", ts.DurableSearch.Count(), len(movieIDs))
	}
}

func movieIntentID(movie map[string]interface{}) (int64, bool) {
	intentID, ok := movie["fulfillmentIntentId"].(float64)
	return int64(intentID), ok
}

func TestRadarrAPIContract_SystemStatus(t *testing.T) {
	ts := SetupTestServer(t)
	defer ts.Close()

	req, _ := http.NewRequest("GET", ts.Server.URL+"/api/v3/system/status", nil)
	req.Header.Set("X-Api-Key", "test-api-key-12345")

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Request failed: %v", err)
	}
	defer resp.Body.Close()

	var status map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&status)

	requiredFields := []string{"version", "osName", "isLinux", "isOsx", "isWindows", "runtimeVersion", "runtimeName"}

	for _, field := range requiredFields {
		if _, ok := status[field]; !ok {
			t.Errorf("Missing required field: %s", field)
		}
	}
}

func TestRadarrAPIContract_QualityProfile(t *testing.T) {
	ts := SetupTestServer(t)
	defer ts.Close()

	req, _ := http.NewRequest("GET", ts.Server.URL+"/api/v3/qualityProfile", nil)
	req.Header.Set("X-Api-Key", "test-api-key-12345")

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Request failed: %v", err)
	}
	defer resp.Body.Close()

	var profiles []map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&profiles)

	if len(profiles) == 0 {
		t.Fatal("Expected at least one quality profile")
	}

	for _, profile := range profiles {
		if _, ok := profile["id"]; !ok {
			t.Error("Quality profile missing 'id' field")
		}
		if _, ok := profile["name"]; !ok {
			t.Error("Quality profile missing 'name' field")
		}
	}
}

func TestRadarrAPIContract_RootFolder(t *testing.T) {
	ts := SetupTestServer(t)
	defer ts.Close()

	req, _ := http.NewRequest("GET", ts.Server.URL+"/api/v3/rootFolder", nil)
	req.Header.Set("X-Api-Key", "test-api-key-12345")

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Request failed: %v", err)
	}
	defer resp.Body.Close()

	var folders []map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&folders)

	if len(folders) == 0 {
		t.Fatal("Expected at least one root folder")
	}

	for _, folder := range folders {
		if _, ok := folder["id"]; !ok {
			t.Error("Root folder missing 'id' field")
		}
		if _, ok := folder["path"]; !ok {
			t.Error("Root folder missing 'path' field")
		}
		if _, ok := folder["accessible"]; !ok {
			t.Error("Root folder missing 'accessible' field")
		}
	}
}

func TestRadarrAPIContract_MovieResponse(t *testing.T) {
	ts := SetupTestServer(t)
	defer ts.Close()

	client := NewMockSeerrClient(ts.Server.URL, "test-api-key-12345", t)

	movie, err := client.RequestMovie("Test Movie", 12345, 2023, 1, "/media/movies", false)
	if err != nil {
		t.Fatalf("Failed to add movie: %v", err)
	}

	requiredFields := []string{
		"id", "title", "tmdbId", "year", "monitored",
		"status", "qualityProfileId", "rootFolderPath", "added",
	}

	for _, field := range requiredFields {
		if _, ok := movie[field]; !ok {
			t.Errorf("Movie response missing required field: %s", field)
		}
	}
}
