package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/nickstrad/flamethrower/internal/guestio"
)

// debugCmd holds hidden helpers for harnesses.
func debugCmd(env *Env) *cobra.Command {
	c := &cobra.Command{Use: "debug", Hidden: true, Short: "Harness helpers"}
	c.AddCommand(auditCmd(env), bucketLsCmd(env), bucketCatCmd(env))
	c.AddCommand(&cobra.Command{Use: "pack-sha DIR", Args: cobra.ExactArgs(1),
		Short: "Print the sha256 of the output payload flame-init would commit for DIR",
		RunE: func(cmd *cobra.Command, args []string) error {
			var buf bytes.Buffer
			n, err := guestio.PackDir(&buf, args[0], guestio.DefaultLimits())
			if err != nil {
				return err
			}
			s := sha256.Sum256(buf.Bytes())
			fmt.Fprintf(env.Out, "sha256:%s %d\n", hex.EncodeToString(s[:]), n)
			return nil
		}})
	return c
}
