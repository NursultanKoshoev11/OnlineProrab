package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCompareAppVersionsOrdersReleases(t *testing.T) {
	for _, testCase := range []struct {
		left  string
		right string
		want  int
	}{
		{"1.0.8", "1.0.7", 1},
		{"1.0.7", "1.0.8", -1},
		{"1.0.8", "1.0.8", 0},
		// Dotted numbers, not text: 10 is newer than 9, and 1.0.10 is newer
		// than 1.0.9 even though it sorts before it as a string.
		{"1.0.10", "1.0.9", 1},
		{"1.10.0", "1.9.9", 1},
		{"2.0.0", "1.99.99", 1},
		// A missing part counts as zero.
		{"1.1", "1.1.0", 0},
		{"1.1.1", "1.1", 1},
		// The build suffix moves on every CI run and means nothing here.
		{"1.0.8+527", "1.0.8", 0},
		{"1.0.8+1", "1.0.8+999", 0},
	} {
		got, ok := CompareAppVersions(testCase.left, testCase.right)
		if !ok {
			t.Errorf("CompareAppVersions(%q, %q) could not compare", testCase.left, testCase.right)
			continue
		}
		if got != testCase.want {
			t.Errorf("CompareAppVersions(%q, %q) = %d, want %d", testCase.left, testCase.right, got, testCase.want)
		}
	}
}

func TestCompareAppVersionsRefusesWhatItCannotRead(t *testing.T) {
	// Refusing to compare is how a typo in configuration lets people in
	// instead of locking everyone out.
	for _, testCase := range [][2]string{
		{"", "1.0.8"},
		{"1.0.8", ""},
		{"latest", "1.0.8"},
		{"1.0.x", "1.0.8"},
		{"1.0.-1", "1.0.8"},
		{"1.0.0.0.1", "1.0.8"},
	} {
		if _, ok := CompareAppVersions(testCase[0], testCase[1]); ok {
			t.Errorf("CompareAppVersions(%q, %q) claimed to compare", testCase[0], testCase[1])
		}
	}
}

func TestAppVersionPublishesTheConfiguredFloor(t *testing.T) {
	oldState := appState
	t.Cleanup(func() { appState = oldState })
	appState = State{MinSupportedAppVersion: "1.0.8"}

	rec := httptest.NewRecorder()
	AppVersion(rec, httptest.NewRequest(http.MethodGet, "/api/v1/app/version", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var body appVersionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("answer is not JSON: %v (%s)", err, rec.Body.String())
	}
	if body.MinimumSupported != "1.0.8" {
		t.Errorf("minimum_supported = %q, want %q", body.MinimumSupported, "1.0.8")
	}
	if cache := rec.Header().Get("Cache-Control"); cache == "" {
		t.Error("the answer is the same for everyone and should be cacheable")
	}
}

func TestAppVersionWithoutConfigurationRetiresNothing(t *testing.T) {
	oldState := appState
	t.Cleanup(func() { appState = oldState })
	appState = State{}

	rec := httptest.NewRecorder()
	AppVersion(rec, httptest.NewRequest(http.MethodGet, "/api/v1/app/version", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var body appVersionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("answer is not JSON: %v", err)
	}
	if body.MinimumSupported != "" {
		t.Errorf("minimum_supported = %q, want empty", body.MinimumSupported)
	}
}

func TestAppVersionRefusesOtherMethods(t *testing.T) {
	rec := httptest.NewRecorder()
	AppVersion(rec, httptest.NewRequest(http.MethodPost, "/api/v1/app/version", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rec.Code)
	}
}
