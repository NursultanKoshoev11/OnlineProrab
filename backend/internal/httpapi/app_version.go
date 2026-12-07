package httpapi

import (
	"net/http"
	"strconv"
	"strings"
)

// appVersionResponse tells the app the oldest release this server still
// serves. The app compares its own version against it and, when it is older,
// shows a screen that sends the person to the store instead of letting them
// hit errors it cannot explain.
//
// The comparison happens in the app, not here: the endpoint then takes no
// input, answers the same thing to everyone, touches no database and can be
// cached, so a release that turns the gate on cannot also take the API down.
type appVersionResponse struct {
	// MinimumSupported is a version like "1.0.8", or "" when no release has
	// been retired yet. An app that cannot parse it must let the person in.
	MinimumSupported string `json:"minimum_supported"`
}

// AppVersion publishes the minimum supported app version.
func AppVersion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		Error(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	// Five minutes is short enough that raising the floor takes effect while
	// people are still using the app, and long enough that the app asking on
	// every launch costs nothing.
	w.Header().Set("Cache-Control", "public, max-age=300")
	JSON(w, http.StatusOK, appVersionResponse{
		MinimumSupported: appState.MinSupportedAppVersion,
	})
}

// CompareAppVersions orders two dotted versions such as "1.0.8" and "1.0.10",
// returning -1, 0 or 1. Missing parts count as zero, so "1.1" equals "1.1.0".
// It reports ok=false when either side is not a dotted number, which is the
// caller's signal to let the person through rather than lock them out on a
// typo in configuration.
func CompareAppVersions(left, right string) (result int, ok bool) {
	leftParts, leftOK := parseAppVersion(left)
	rightParts, rightOK := parseAppVersion(right)
	if !leftOK || !rightOK {
		return 0, false
	}
	for i := 0; i < len(leftParts) || i < len(rightParts); i++ {
		var a, b int
		if i < len(leftParts) {
			a = leftParts[i]
		}
		if i < len(rightParts) {
			b = rightParts[i]
		}
		switch {
		case a < b:
			return -1, true
		case a > b:
			return 1, true
		}
	}
	return 0, true
}

// parseAppVersion splits "1.0.8" into its numbers. A build suffix such as
// "1.0.8+527" is ignored: the stores compare the version name, and the build
// number moves on every CI run.
func parseAppVersion(value string) ([]int, bool) {
	value = strings.TrimSpace(value)
	if build := strings.IndexByte(value, '+'); build >= 0 {
		value = value[:build]
	}
	if value == "" {
		return nil, false
	}
	fields := strings.Split(value, ".")
	if len(fields) > 4 {
		return nil, false
	}
	numbers := make([]int, 0, len(fields))
	for _, field := range fields {
		number, err := strconv.Atoi(field)
		if err != nil || number < 0 {
			return nil, false
		}
		numbers = append(numbers, number)
	}
	return numbers, true
}
