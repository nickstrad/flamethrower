package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/httpapi"
)

func nodeCmd(env *Env) *cobra.Command {
	c := &cobra.Command{Use: "node", Short: "List, drain and evict nodes"}
	c.AddCommand(&cobra.Command{Use: "ls", Short: "List nodes",
		Long: "Output (--json): [{node_id, name, arch, capabilities, fc_version, capacity, state, session_id, last_seq, last_heartbeat_at}].",
		RunE: func(cmd *cobra.Command, args []string) error {
			ns, err := env.client().Nodes(cmd.Context())
			if err != nil {
				return err
			}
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
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%dc/%dM/%dM\t%v\t%s\n", n.Name, n.NodeID[:8], n.Arch, n.State, s,
					n.Capacity.VCPUs, n.Capacity.MemMiB, n.Capacity.DiskMiB, n.Capabilities, ago(n.LastHeartbeatAt))
			}
			return tw.Flush()
		}})
	c.AddCommand(drainCmd(env), evictCmd(env))
	return c
}

const nodeArgHelp = `NODE is a full node ID, a unique prefix of one (flame node ls shows the first 8
characters), or a node name. A prefix or name that matches several nodes is refused
(exit 2) with the candidates listed; one that matches none is an error (exit 1).`

// resolveNode turns a node argument into a node ID (N6, edge 16): a full ID is used as
// given; otherwise the nodes are listed and the argument must match exactly one by name
// or by ID prefix.
func resolveNode(ctx context.Context, env *Env, arg string) (domain.NodeID, error) {
	if id, err := domain.ParseNodeID(arg); err == nil {
		return id, nil
	}
	if arg == "" {
		return domain.NodeID{}, UsageError{errors.New("a node ID, ID prefix or name is required")}
	}
	ns, err := env.client().Nodes(ctx)
	if err != nil {
		return domain.NodeID{}, err
	}
	var hits []httpapi.NodeDTO
	for _, n := range ns {
		if n.Name == arg || strings.HasPrefix(n.NodeID, strings.ToLower(arg)) {
			hits = append(hits, n)
		}
	}
	switch len(hits) {
	case 0:
		return domain.NodeID{}, fmt.Errorf("no node has the name or ID prefix %q (flame node ls lists them)", arg)
	case 1:
		return domain.ParseNodeID(hits[0].NodeID)
	}
	var cands []string
	for _, n := range hits {
		cands = append(cands, fmt.Sprintf("%s (%s, %s)", n.NodeID, n.Name, n.State))
	}
	return domain.NodeID{}, UsageError{fmt.Errorf("%q matches %d nodes; use a longer prefix or the full ID: %s",
		arg, len(hits), strings.Join(cands, "; "))}
}

func evictCmd(env *Env) *cobra.Command {
	return &cobra.Command{Use: "evict NODE", Args: cobra.ExactArgs(1),
		Short: "End a node's session (operator override for a copied identity)",
		Long:  "Ends the node's current session at once: its live attempts go through the loss path.\n\n" + nodeArgHelp,
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := resolveNode(cmd.Context(), env, args[0])
			if err != nil {
				return err
			}
			if err := env.client().Evict(cmd.Context(), id); err != nil {
				return err
			}
			if !env.JSON {
				fmt.Fprintf(env.Out, "%s evicted\n", id)
			}
			return nil
		}}
}

func drainCmd(env *Env) *cobra.Command {
	return &cobra.Command{Use: "drain NODE", Args: cobra.ExactArgs(1),
		Short: "Stop granting work to a node; running attempts finish or are handed back",
		Long:  "Starts a drain: the node gets no new work and leaves once its attempts finish or are handed back.\n\n" + nodeArgHelp,
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := resolveNode(cmd.Context(), env, args[0])
			if err != nil {
				return err
			}
			if err := env.client().Drain(cmd.Context(), id); err != nil {
				return err
			}
			if !env.JSON {
				fmt.Fprintf(env.Out, "%s drained\n", id)
			}
			return nil
		}}
}
