//go:build !linux && !darwin

package watchdog

import "errors"

// diskUsage is unavailable away from Unix. The watchdog only ever runs in a
// Linux container; this exists so the package still builds on a developer's
// Windows machine.
func diskUsage(string) (DiskUsage, error) {
	return DiskUsage{}, errors.New("измерение диска доступно только на Unix")
}
