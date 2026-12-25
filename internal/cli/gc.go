package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

func gcCmd(env *Env) *cobra.Command {
	return &cobra.Command{Use: "gc", Args: cobra.NoArgs,
		Short: "Report what offline garbage collection would delete (deleting is `flamed gc --delete`)",
		Long: "Report what offline garbage collection would delete. The report names at most 500 keys and says\n" +
			"when it left some out; the counts and bytes are always of the whole set.\n\n" +
			"Output (--json): {losing_attempt_files[], old_epoch_attempt_files[], unreachable_blobs[],\n" +
			"losing_attempt_file_count, old_epoch_attempt_file_count, unreachable_blob_count, truncated, bytes,\n" +
			"kept_specs, kept_results, kept_manifests, kept_winners, kept_blobs}.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := env.client().GC(cmd.Context())
			if err != nil {
				return err
			}
			if env.JSON {
				return env.printJSON(r)
			}
			fmt.Fprintf(env.Out, "kept: %d specs, %d results, %d image manifests, %d winning attempts, %d blobs\n",
				r.KeptSpecs, r.KeptResults, r.KeptManifests, r.KeptWinners, r.KeptBlobs)
			fmt.Fprintf(env.Out, "deletable: %d losing-attempt files, %d old-epoch attempt files, %d unreachable blobs, %d bytes\n",
				r.LosingCount, r.OldCount, r.BlobCount, r.Bytes)
			listed := 0
			for _, l := range [][]string{r.LosingAttempts, r.OldAttempts, r.Blobs} {
				for _, k := range l {
					fmt.Fprintf(env.Out, "  %s\n", k)
					listed++
				}
			}
			if r.Truncated {
				fmt.Fprintf(env.Out, "(listing truncated: %d of %d keys shown; the counts above are of the whole set)\n",
					listed, r.LosingCount+r.OldCount+r.BlobCount)
			}
			return nil
		}}
}
