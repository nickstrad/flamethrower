// Story: secrets come from the environment or a private file; a file readable by others
// is refused rather than silently used.
package secret

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGet(t *testing.T) {
	t.Setenv("FLAME_T_SECRET", "")
	t.Setenv("FLAME_T_SECRET_FILE", "")
	if v, err := Get("FLAME_T_SECRET"); v != "" || err != nil {
		t.Fatalf("unset: %q %v", v, err)
	}
	p := filepath.Join(t.TempDir(), "s")
	if err := os.WriteFile(p, []byte("abc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLAME_T_SECRET_FILE", p)
	if v, err := Get("FLAME_T_SECRET"); v != "abc" || err != nil {
		t.Fatalf("file: %q %v", v, err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Get("FLAME_T_SECRET"); err == nil {
		t.Fatal("0644 file accepted")
	}
	t.Setenv("FLAME_T_SECRET", "env")
	if v, _ := Get("FLAME_T_SECRET"); v != "env" {
		t.Fatalf("env: %q", v)
	}
}
