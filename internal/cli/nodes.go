package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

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
	var wait bool
	var timeout time.Duration
	c := &cobra.Command{Use: "drain NODE", Args: cobra.ExactArgs(1),
		Short: "Stop granting work to a node; running attempts finish or are handed back",
		Long: `Starts a drain: the node gets no new work, its running attempts finish or are handed
back within the drain grace (60 s by default), and then the agent deregisters and the
node is LEFT. Without --wait the command returns as soon as the drain has started.
With --wait it returns once the node has left (exit 0), or exits 4 when --timeout runs
out first.

` + nodeArgHelp,
		RunE: func(cmd *cobra.Command, args []string) error {
			if timeout < 0 {
				return UsageError{errors.New("--timeout must not be negative")}
			}
			if timeout > 0 && !wait {
				return UsageError{errors.New("--timeout needs --wait")}
			}
			ctx := cmd.Context()
			id, err := resolveNode(ctx, env, args[0])
			if err != nil {
				return err
			}
			if err := env.client().Drain(ctx, id); err != nil {
				return err
			}
			if !wait {
				if !env.JSON {
					fmt.Fprintf(env.Out, "%s drain started: no new work; it leaves once its attempts finish or are handed back (--wait waits for that)\n", id)
				}
				return nil
			}
			return waitLeft(ctx, env, id, timeout)
		}}
	c.Flags().BoolVar(&wait, "wait", false, "return only when the node has left (LEFT)")
	c.Flags().DurationVar(&timeout, "timeout", 0, "with --wait: give up after this long (exit 4); 0 waits until the node has left")
	return c
}

// waitLeft polls the node list until id is LEFT (N6, edge 22). A node that goes LOST
// while draining may still come back and finish its drain, so the wait goes on (and
// says so once). Infrastructure errors while polling are retried.
func waitLeft(ctx context.Context, env *Env, id domain.NodeID, timeout time.Duration) error {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	cl := env.client()
	state, saidLost, saidErr := "", false, false
	for {
		ns, err := cl.Nodes(ctx)
		switch {
		case err == nil:
			found := false
			for _, n := range ns {
				if n.NodeID == id.String() {
					found, state = true, n.State
				}
			}
			if !found {
				return fmt.Errorf("node %s is no longer listed", id)
			}
			if state == "LEFT" {
				if !env.JSON {
					fmt.Fprintf(env.Out, "%s drained: LEFT\n", id)
				}
				return nil
			}
			if state == "LOST" && !saidLost {
				fmt.Fprintf(env.Err, "flame: node %s is LOST (no heartbeats) while draining; still waiting for it to leave\n", id)
				saidLost = true
			}
		case ctx.Err() != nil:
		case errors.Is(err, domain.ErrInfrastructure) || errors.Is(err, domain.ErrOverload):
			if !saidErr {
				fmt.Fprintf(env.Err, "flame: drain --wait %s: %v; still waiting\n", id, err)
				saidErr = true
			}
		default:
			return err
		}
		select {
		case <-ctx.Done():
			if timeout > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return ExitError{ExitNotTerminal, fmt.Errorf("node %s has not left after %s (state %s)", id, timeout, state)}
			}
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}
