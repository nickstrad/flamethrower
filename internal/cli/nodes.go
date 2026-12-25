package cli

import (
	"fmt"
	"sort"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/httpapi"
)

// drainText says what a drain did, by the state flamed found the node in (PLAN.md D27).
func drainText(r httpapi.DrainResponse) string {
	switch {
	case r.DrainPending:
		return fmt.Sprintf("%s is LOST: drain recorded and pending; it will drain when it registers again "+
			"(`flame node evict` ends it now)", r.NodeID)
	case r.State == "ACTIVE":
		return fmt.Sprintf("%s was ACTIVE: draining now; no new work, running attempts finish or are handed back", r.NodeID)
	case r.State == "DRAINING":
		return fmt.Sprintf("%s is already DRAINING: nothing to do", r.NodeID)
	case r.State == "LEFT":
		return fmt.Sprintf("%s has already LEFT: nothing to drain", r.NodeID)
	}
	return fmt.Sprintf("%s was %s: nothing done", r.NodeID, r.State)
}

func nodeCmd(env *Env) *cobra.Command {
	c := &cobra.Command{Use: "node", Short: "List, drain and evict nodes"}
	c.AddCommand(&cobra.Command{Use: "ls", Short: "List nodes",
		Long: "Lists every node, following the pages of GET /v1/nodes, sorted by name.\n\n" +
			"Output (--json): [{node_id, name, arch, capabilities, fc_version, capacity, state, session_id, last_seq, " +
			"last_heartbeat_at, drain_pending}]. drain_pending appears on a LOST node with a drain recorded for its return.",
		RunE: func(cmd *cobra.Command, args []string) error {
			ns, err := env.client().Nodes(cmd.Context())
			if err != nil {
				return err
			}
			sort.SliceStable(ns, func(i, j int) bool {
				if ns[i].Name != ns[j].Name {
					return ns[i].Name < ns[j].Name
				}
				return ns[i].NodeID < ns[j].NodeID
			})
			if env.JSON {
				return env.printJSON(ns)
			}
			tw := tabwriter.NewWriter(env.Out, 2, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tNODE\tARCH\tSTATE\tSESSION\tCAPACITY\tCAPS\tLAST BEAT")
			for _, n := range ns {
				s := n.SessionID
				if len(s) > 8 {
					s = s[:8]
				}
				state := n.State
				if n.DrainPending {
					state += " (drain pending)"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%dc/%dM/%dM\t%v\t%s\n", n.Name, n.NodeID[:8], n.Arch, state, s,
					n.Capacity.VCPUs, n.Capacity.MemMiB, n.Capacity.DiskMiB, n.Capabilities, ago(n.LastHeartbeatAt))
			}
			return tw.Flush()
		}})
	for _, verb := range []string{"drain", "evict"} {
		verb := verb
		c.AddCommand(&cobra.Command{Use: verb + " NODE_ID", Args: cobra.ExactArgs(1),
			Short: map[string]string{"drain": "Stop granting work to a node; running attempts finish or are handed back",
				"evict": "End a node's session (operator override for a copied identity)"}[verb],
			Long: map[string]string{"drain": "Ask a node to leave. An ACTIVE node starts draining at once. A LOST node (no heartbeat\n" +
				"for the session TTL) cannot be reached: the drain is recorded and the node drains when it\n" +
				"registers again. A node that is already DRAINING or has LEFT is left alone. The output says\n" +
				"which of these happened.\n\n" +
				"Output (--json): {node_id, state, drain_pending}; state is the state the node was found in.",
				"evict": "End a node's session now; the node is LEFT. A drain recorded for a LOST node is dropped with it."}[verb],
			RunE: func(cmd *cobra.Command, args []string) error {
				id, err := domain.ParseNodeID(args[0])
				if err != nil {
					return UsageError{err}
				}
				if verb == "drain" {
					r, err := env.client().Drain(cmd.Context(), id)
					if err != nil {
						return err
					}
					if env.JSON {
						return env.printJSON(r)
					}
					fmt.Fprintln(env.Out, drainText(r))
					return nil
				}
				err = env.client().Evict(cmd.Context(), id)
				if err == nil && !env.JSON {
					fmt.Fprintf(env.Out, "%s evicted\n", id)
				}
				return err
			}})
	}
	return c
}
