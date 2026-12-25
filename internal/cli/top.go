package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/httpapi"
)

// clearScreen moves the cursor home and erases the display.
const clearScreen = "\x1b[H\x1b[2J"

func topCmd(env *Env) *cobra.Command {
	var once bool
	var every time.Duration
	c := &cobra.Command{
		Use:   "top",
		Short: "Show nodes, the queue and running attempts, refreshing until interrupted",
		Long: `Show nodes, queue depth, queue age and running attempts.

Output (--json, one frame): {taken_at, jobs{STATE: n}, queue_depth, queue_age_ms, node_states{STATE: n}, running,
attempts[{job_id, attempt_id, ordinal, node_id, state, granted_at, age_ms}], completions{reason: n},
reaper_ticks, reaper_errors, nodes[{node_id, name, arch, state, session_id, capacity, used, attempts,
beat_age_ms, ...}], nodes_truncated}. nodes lists at most 500 rows, nodes with a session first;
node_states counts every node.`,
		Args: cobra.ExactArgs(0),
		RunE: func(cmd *cobra.Command, args []string) error {
			if every < 100*time.Millisecond {
				return UsageError{fmt.Errorf("--interval must be at least 100ms")}
			}
			parent := cmd.Context()
			if parent == nil {
				parent = context.Background()
			}
			ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
			defer stop()
			cl := env.client()
			frame := func() (httpapi.StatusResponse, error) {
				c, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				return cl.Status(c)
			}
			if once || env.JSON {
				st, err := frame()
				if err != nil {
					return err
				}
				if env.JSON {
					return env.printJSON(st)
				}
				return renderTop(env.Out, st)
			}
			t := time.NewTicker(every)
			defer t.Stop()
			for {
				st, err := frame()
				if ctx.Err() != nil {
					return nil
				}
				if errors.Is(err, domain.ErrAuth) {
					// Definitive (D31): the token will not get better by asking again.
					// Main prints it as an authentication failure and exits 1.
					return err
				}
				fmt.Fprint(env.Out, clearScreen)
				if err != nil {
					// flamed may be restarting: say so and keep trying.
					fmt.Fprintf(env.Out, "flame top: %v\n", err)
				} else if err := renderTop(env.Out, st); err != nil {
					return err
				}
				select {
				case <-ctx.Done():
					return nil
				case <-t.C:
				}
			}
		},
	}
	c.Flags().BoolVar(&once, "once", false, "print one frame and exit")
	c.Flags().DurationVar(&every, "interval", 2*time.Second, "refresh interval")
	return c
}

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	if id == "" {
		return "-"
	}
	return id
}

func age(ms int64) string {
	return (time.Duration(ms) * time.Millisecond).Round(time.Second).String()
}

// renderTop writes one frame of `flame top`.
func renderTop(w io.Writer, st httpapi.StatusResponse) error {
	fmt.Fprintf(w, "flame top  %s   queue depth %d   queue age %s   running %d\n",
		st.TakenAt.UTC().Format(time.RFC3339), st.QueueDepth, age(st.QueueAgeMS), st.Running)
	fmt.Fprintf(w, "jobs: %d pending, %d running, %d succeeded, %d failed, %d cancelled   reaper: %d ticks, %d errors\n\n",
		st.Jobs["PENDING"], st.Jobs["RUNNING"], st.Jobs["SUCCEEDED"], st.Jobs["FAILED"], st.Jobs["CANCELLED"],
		st.ReaperTicks, st.ReaperErrors)

	tw := tabwriter.NewWriter(w, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tARCH\tSTATE\tSESSION\tCAPACITY\tUSED\tLAST BEAT")
	names := map[string]string{}
	for _, n := range st.Nodes {
		names[n.NodeID] = n.Name
		state := n.State
		if n.DrainPending {
			state += " (drain pending)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s ago\n", clean(n.Name), n.Arch, state, short(n.SessionID),
			capText(n.Capacity), capText(n.Used), age(n.BeatAgeMS))
	}
	if len(st.Nodes) == 0 {
		fmt.Fprintln(tw, "(no nodes)")
	}
	if st.NodesTruncated {
		total := 0
		for _, n := range st.NodeStates {
			total += n
		}
		fmt.Fprintf(tw, "(node list truncated: %d of %d nodes shown, those with a session first; `flame node ls` lists all)\n",
			len(st.Nodes), total)
	}
	if err := tw.Flush(); err != nil {
		return err
	}

	fmt.Fprintln(w)
	tw = tabwriter.NewWriter(w, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "JOB\tATTEMPT\tNODE\tSTATE\tAGE")
	for _, a := range st.Attempts {
		node := names[a.NodeID]
		if node == "" {
			node = short(a.NodeID)
		}
		// Job IDs are printed whole, to be pasted into `flame job`.
		fmt.Fprintf(tw, "%s\t%s #%d\t%s\t%s\t%s\n", a.JobID, short(a.AttemptID), a.Ordinal, clean(node), a.State, age(a.AgeMS))
	}
	if len(st.Attempts) == 0 {
		fmt.Fprintln(tw, "(nothing running)")
	}
	if more := st.Running - len(st.Attempts); more > 0 {
		fmt.Fprintf(tw, "(%d more not listed)\n", more)
	}
	return tw.Flush()
}

func capText(c httpapi.CapacityDTO) string {
	return fmt.Sprintf("%dc/%dM/%dM", c.VCPUs, c.MemMiB, c.DiskMiB)
}

// clean drops control characters, so a node name cannot drive the terminal.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return -1
		}
		return r
	}, s)
}
