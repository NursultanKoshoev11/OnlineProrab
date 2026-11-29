package httpapi

import (
	"net/http"
	"strconv"
)

const (
	defaultListLimit = 2000
	maxListLimit     = 5000
)

// listWindow reads the paging window of a list request. The defaults are large
// enough that an ordinary project still arrives in one response, while a very
// long history can no longer hang the request.
func listWindow(r *http.Request) (limit int, offset int) {
	limit = defaultListLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	if limit > maxListLimit {
		limit = maxListLimit
	}
	if raw := r.URL.Query().Get("offset"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			offset = parsed
		}
	}
	return limit, offset
}
