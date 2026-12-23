//go:build !linux

package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

func preflightCmd(env *Env) *cobra.Command {
	return &cobra.Command{Use: "preflight", Short: "Check this host (Linux only)",
		RunE: func(*cobra.Command, []string) error { return fmt.Errorf("preflight runs on Linux only") }}
}

func runLocalCmd(env *Env) *cobra.Command {
	return &cobra.Command{Use: "run-local", Short: "Boot one microVM on this host (Linux only)",
		RunE: func(*cobra.Command, []string) error { return fmt.Errorf("run-local runs on Linux only") }}
}
