// Package secret reads secrets from the environment or from a 0600 file, never from
// flags (CODING-APPROACH.md, PLAN.md section 2.5).
package secret

import (
	"fmt"
	"os"
	"strings"
)

// Get returns $NAME, or the trimmed contents of the file named by $NAME_FILE, which must
// not be readable by group or others. It returns "" if neither is set.
func Get(name string) (string, error) {
	if v := os.Getenv(name); v != "" {
		return v, nil
	}
	p := os.Getenv(name + "_FILE")
	if p == "" {
		return "", nil
	}
	fi, err := os.Stat(p)
	if err != nil {
		return "", fmt.Errorf("%s_FILE: %w", name, err)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s_FILE %s has mode %v; want 0600", name, p, fi.Mode().Perm())
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", fmt.Errorf("%s_FILE: %w", name, err)
	}
	return strings.TrimSpace(string(b)), nil
}
