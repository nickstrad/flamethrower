package cli

import (
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/nickstrad/flamethrower/internal/domain"
)

func nodeCmd(env *Env) *cobra.Command {
	c := &cobra.Command{Use: "node", Short: "List, drain and evict nodes"}
	c.AddCommand(&cobra.Command{Use: "ls", Short: "List nodes",
		Long: "Output (--json): [{node_id, name, arch, capabilities, fc_version, agent_version, capacity, state, session_id, last_seq, last_heartbeat_at}]. " +
			"VERSION is the agent's version (PLAN.md D38); \"-\" for an agent too old to report one.",
		RunE: func(cmd *cobra.Command, args []string) error {
			ns, err := env.client().Nodes(cmd.Context())
			if err != nil {
				return err
			}
			if env.JSON {
				return env.printJSON(ns)
			}
			tw := tabwriter.NewWriter(env.Out, 2, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tNODE\tARCH\tVERSION\tSTATE\tSESSION\tCAPACITY\tCAPS\tLAST BEAT")
			for _, n := range ns {
				s := n.SessionID
				if len(s) > 8 {
					s = s[:8]
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%dc/%dM/%dM\t%v\t%s\n", n.Name, n.NodeID[:8], n.Arch, agentVersion(n.AgentVersion), n.State, s,
					n.Capacity.VCPUs, n.Capacity.MemMiB, n.Capacity.DiskMiB, n.Capabilities, ago(n.LastHeartbeatAt))
			}
			return tw.Flush()
		}})
	for _, verb := range []string{"drain", "evict"} {
		verb := verb
		c.AddCommand(&cobra.Command{Use: verb + " NODE_ID", Args: cobra.ExactArgs(1),
			Short: map[string]string{"drain": "Stop granting work to a node; running attempts finish or are handed back",
				"evict": "End a node's session (operator override for a copied identity)"}[verb],
			RunE: func(cmd *cobra.Command, args []string) error {
				id, err := domain.ParseNodeID(args[0])
				if err != nil {
					return UsageError{err}
				}
				if verb == "drain" {
					err = env.client().Drain(cmd.Context(), id)
				} else {
					err = env.client().Evict(cmd.Context(), id)
				}
				if err == nil && !env.JSON {
					fmt.Fprintf(env.Out, "%s %sed\n", id, verb)
				}
				return err
			}})
	}
	return c
}
