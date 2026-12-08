//go:build e2e

package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// TestAppVersionFloorIsPublished guards the contract every installed app
// relies on at startup. The app asks for the oldest release the server still
// serves before anyone signs in, so this endpoint must answer without a
// token; if it ever started requiring one, every phone would silently fall
// back to "no answer" and the update screen would never appear.
func TestAppVersionFloorIsPublished(t *testing.T) {
	baseURL := strings.TrimRight(os.Getenv("E2E_BASE_URL"), "/")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:8080"
	}
	client := &apiClient{baseURL: baseURL, http: &http.Client{Timeout: 20 * time.Second}}
	waitForReady(t, client)

	response, err := client.http.Get(baseURL + "/api/v1/app/version")
	if err != nil {
		t.Fatalf("GET /api/v1/app/version: %v", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 8<<10))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/app/version = %d, want 200: %s", response.StatusCode, body)
	}
	// Phones ask on every launch, so the answer has to be cacheable.
	if cache := response.Header.Get("Cache-Control"); !strings.Contains(cache, "max-age=") {
		t.Errorf("Cache-Control = %q, want a max-age", cache)
	}

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	value, ok := payload["minimum_supported"]
	if !ok {
		t.Fatalf("answer %s has no minimum_supported field", body)
	}
	if _, isString := value.(string); !isString {
		t.Fatalf("minimum_supported = %v, want a string", value)
	}
	// The local stack sets no floor, which is also how production starts:
	// nobody is asked to update until a release is deliberately retired.
	if value != "" {
		t.Errorf("minimum_supported = %q on a stack that sets none", value)
	}
}
