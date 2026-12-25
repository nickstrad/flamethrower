// Package cli is the flame command line: it parses input, calls the typed client and
// renders output. It contains no control-plane behaviour. Exit codes: 0 success or help;
// 2 flag or syntax error; 1 validation or runtime failure (CODING-APPROACH.md section 3).
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/nickstrad/flamethrower/internal/httpapi"
	"github.com/nickstrad/flamethrower/internal/version"
)

// UsageError marks a flag or syntax error (exit 2).
type UsageError struct{ error }

// Env is what commands share.
type Env struct {
	Out, Err io.Writer
	JSON     bool
	URL      string
	Token    string
}

func (e *Env) client() *httpapi.Client {
	c := httpapi.NewClient(e.URL, e.Token)
	return c
}

func (e *Env) printJSON(v any) error {
	enc := json.NewEncoder(e.Out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// Main runs the CLI and returns the process exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	env := &Env{Out: stdout, Err: stderr}
	root := &cobra.Command{
		Use:           "flame",
		Short:         "Flamethrower: run batch jobs in Firecracker microVMs on a cluster",
		SilenceUsage:  true,
		SilenceErrors: true,
		// cobra 1.2+ adds a `completion` command by default; the CLI's command set is the
		// one README.md and docs/ux-work-guide.md document, so it stays off.
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
		// --version: version, commit and agent protocol number (PLAN.md D38).
		Version: version.Line("flame"),
	}
	root.SetVersionTemplate("{{.Version}}\n")
	root.PersistentFlags().BoolVar(&env.JSON, "json", false, "machine-readable JSON output")
	root.PersistentFlags().StringVar(&env.URL, "url", envOr("FLAME_URL", "http://127.0.0.1:7700"), "flamed's advertised URL (env FLAME_URL)")
	env.Token = os.Getenv("FLAME_API_TOKEN")
	root.SetFlagErrorFunc(func(c *cobra.Command, err error) error { return UsageError{err} })
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.AddCommand(preflightCmd(env), runLocalCmd(env), jobCmd(env), nodeCmd(env), imageCmd(env), debugCmd(env), topCmd(env), gcCmd(env))
	root.SetArgs(args)
	err := root.Execute()
	if err == nil {
		return 0
	}
	fmt.Fprintf(stderr, "flame: %v\n", err)
	var ue UsageError
	if errors.As(err, &ue) || strings.HasPrefix(err.Error(), "unknown command") || strings.Contains(err.Error(), "accepts") {
		return 2
	}
	return 1
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func ago(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return time.Since(t).Round(time.Second).String() + " ago"
}
