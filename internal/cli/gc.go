package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

func gcCmd(env *Env) *cobra.Command {
	return &cobra.Command{Use: "gc", Args: cobra.NoArgs,
		Short: "Report what offline garbage collection would delete (deleting is `flamed gc --delete`)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := env.client().GC(cmd.Context())
			if err != nil {
				return err
			}
			if env.JSON {
				return env.printJSON(r)
			}
			fmt.Fprintf(env.Out, "kept: %d specs, %d results, %d image manifests, %d winning attempts, %d failed jobs' final attempts, %d blobs\n",
				r.KeptSpecs, r.KeptResults, r.KeptManifests, r.KeptWinners, r.KeptFinal, r.KeptBlobs)
			fmt.Fprintf(env.Out, "deletable: %d losing-attempt files, %d old-epoch attempt files, %d unreachable blobs, %d bytes\n",
				len(r.LosingAttempts), len(r.OldAttempts), len(r.Blobs), r.Bytes)
			for _, l := range [][]string{r.LosingAttempts, r.OldAttempts, r.Blobs} {
				for _, k := range l {
					fmt.Fprintf(env.Out, "  %s\n", k)
				}
			}
			return nil
		}}
}
