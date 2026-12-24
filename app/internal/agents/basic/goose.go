package basic

import "strings"

// What only Goose does, as version 1.64.0 did it.

// noGooseProvider reports Goose's answer to session/new when nobody set a provider up: an internal error that names the
// setting it misses.
func noGooseProvider(err *rpcError) bool {
	return strings.Contains(string(err.Data), "Configuration value not found: GOOSE_PROVIDER")
}
