// Package cli is the flame command line: it parses input, calls the typed client and
// renders output. It contains no control-plane behaviour. Exit codes are the table in
// ExitCodesHelp (CODING-APPROACH.md section 3; N6): 0 success or help; 1 an error
// (validation, not found, infrastructure); 2 a flag or syntax error; 3, 4 and 5 say how
// a job ended, or that it has not ended yet, for the commands that wait for or read a
// job's result.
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
)

// UsageError marks a flag or syntax error (exit 2).
type UsageError struct{ error }

// Exit codes (N6). 1 and 2 are what every command has always used; 3-5 are new. The
// ruling (PLAN.md section 13.4) asked for FAILED to be 1, but 1 already means "the
// command failed" (an unreachable flamed, a refused request), so FAILED takes 5 and a
// script can tell a job that failed from a command that did.
const (
	ExitOK          = 0 // success; for the job-result commands: the job SUCCEEDED
	ExitFailure     = 1 // validation, not found, or infrastructure error
	ExitUsage       = 2 // flag or syntax error, or an ambiguous name
	ExitCancelled   = 3 // the job is CANCELLED
	ExitNotTerminal = 4 // the job is not terminal yet (a wait timed out; a result asked too early)
	ExitFailed      = 5 // the job is FAILED
)

// ExitCodesHelp is the exit-code table, shown by `flame --help` and the job commands'
// help, and copied in docs/ux-work-guide.md.
const ExitCodesHelp = `Exit codes:
  0  success; for job wait, job result and job submit --wait: the job SUCCEEDED
  1  error: a refused request, an unknown job or node, flamed or its stores unreachable
  2  usage: a bad flag or argument, or a node name or ID prefix that matches several nodes
  3  the job is CANCELLED            (job wait, job result, job submit --wait)
  4  the job is not terminal yet: --timeout or --wait-timeout ran out, or job result
     or job logs asked for a job that is still running
  5  the job is FAILED               (job wait, job result, job submit --wait)`

// ExitError ends the command with a given exit code; its message goes to stderr.
type ExitError struct {
	Code int
	Err  error
}

func (e ExitError) Error() string { return e.Err.Error() }
func (e ExitError) Unwrap() error { return e.Err }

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
		Long:          "Flamethrower: run batch jobs in Firecracker microVMs on a cluster.\n\n" + ExitCodesHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		// cobra 1.2+ adds a `completion` command by default; the CLI's command set is the
		// one README.md and docs/ux-work-guide.md document, so it stays off.
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
	}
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
	var ee ExitError
	if errors.As(err, &ee) {
		return ee.Code
	}
	var ue UsageError
	if errors.As(err, &ue) || strings.HasPrefix(err.Error(), "unknown command") || strings.Contains(err.Error(), "accepts") {
		return ExitUsage
	}
	return ExitFailure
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
