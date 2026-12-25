// Package images carries images/pins.env into the binaries that need a pin without a
// checkout (PLAN.md section 6.1): flame-agent checks the jailer it runs against
// JAILER_BIN_SHA256_X86_64 (D36).
package images

import (
	_ "embed"
	"strings"
)

//go:embed pins.env
var pinsEnv string

// Pin returns the value of KEY in pins.env (KEY=VALUE lines, no shell expansion), or "".
func Pin(key string) string {
	for _, line := range strings.Split(pinsEnv, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok && k == key {
			return v
		}
	}
	return ""
}
