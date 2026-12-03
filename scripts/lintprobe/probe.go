// Package probe is a deliberately violating lint probe: scripts/lint_probe.sh runs
// golangci-lint over this module and fails unless each of the five defect linters
// reports its shape here. Its own go.mod keeps every root tool (go list, vet, test,
// deadcode) out of it, and nothing imports it.
package probe

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
)

var probeCtx struct{ ctx context.Context }

func probeNilerr() error {
	_, err := strconv.Atoi("x")
	if err != nil {
		return nil
	}
	return nil
}

func probeAssert(v any) string { return v.(string) }

func probeNoctx() { _, _ = http.Get("http://127.0.0.1") }

func probeJSON(c chan int) { _, _ = json.Marshal(c) }
