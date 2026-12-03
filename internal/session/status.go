package session

import "fmt"

// CheckStatus applies the session list's closed status set to a status
// filter: an empty status is no filter (nil) and any other value outside
// validStatusFilters is ErrUsage, the refusal List gives. It is pure — no
// store handle and no read — so a composition layer refuses an unknown
// status before it touches a store. The set is the single one declared in
// storeext.go (validStatusFilters), reached without an import because it is
// package-level, so this file keeps the package's domain-only imports.
func CheckStatus(status string) error {
	if status != "" && !validStatusFilters[status] {
		return fmt.Errorf("%w: unknown status %q", ErrUsage, status)
	}
	return nil
}
