package cli

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/guestio"
	"github.com/nickstrad/flamethrower/internal/httpapi"
)

func jobCmd(env *Env) *cobra.Command {
	c := &cobra.Command{Use: "job", Short: "Submit, inspect and cancel jobs"}
	c.AddCommand(submitCmd(env), getCmd(env), lsCmd(env), historyCmd(env), cancelCmd(env), resultCmd(env), logsCmd(env), waitCmd(env))
	return c
}

func parseJobID(s string) (domain.JobID, error) {
	id, err := domain.ParseJobID(s)
	if err != nil {
		return id, UsageError{err}
	}
	return id, nil
}

// blobHTTP carries blob and output transfers through signed URLs. No overall timeout
// (a 4 GiB rootfs may take minutes), but bounded connect, TLS and response-header waits,
// so a store that stops answering fails the transfer instead of hanging it; the caller's
// context bounds the whole. Ctrl-C ends the process as usual.
var blobHTTP = &http.Client{Transport: &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	TLSHandshakeTimeout:   15 * time.Second,
	ResponseHeaderTimeout: 60 * time.Second,
	IdleConnTimeout:       90 * time.Second,
}}

// uploadBlob puts one local file into the bucket through a signed URL. The file is
// streamed twice (hash, then upload), never held in memory.
func uploadBlob(ctx context.Context, cl *httpapi.Client, path string) (domain.Digest, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return domain.Digest{}, 0, err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return domain.Digest{}, 0, err
	}
	d, err := domain.ParseDigest("sha256:" + hex.EncodeToString(h.Sum(nil)))
	if err != nil {
		return d, 0, err
	}
	ups, err := cl.BlobUploads(ctx, []string{d.String()})
	if err != nil {
		return d, 0, err
	}
	if len(ups) == 1 && ups[0].Put != nil {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return d, 0, err
		}
		p := ups[0].Put
		req, err := http.NewRequestWithContext(ctx, p.Method, p.URL, f)
		if err != nil {
			return d, 0, err
		}
		req.ContentLength = size
		for k, v := range p.Headers {
			req.Header.Set(k, v)
		}
		resp, err := blobHTTP.Do(req)
		if err != nil {
			return d, 0, fmt.Errorf("upload %s: transport error", filepath.Base(path))
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return d, 0, fmt.Errorf("upload %s: HTTP %d", filepath.Base(path), resp.StatusCode)
		}
	}
	return d, size, nil
}

func submitCmd(env *Env) *cobra.Command {
	var id, image, arch string
	var inputs []string
	var envs []string
	var res httpapi.ResourcesDTO
	var timeout, maxAttempts int
	var wait bool
	c := &cobra.Command{
		Use:   "submit --image NAME:TAG [--input NAME=PATH]... -- COMMAND [ARGS...]",
		Short: "Submit a job (prints its ID to stderr before sending; resend with --id)",
		Long: `Submit a job. The job ID is generated before the first send and printed to stderr,
so an interrupted submit can be repeated with --id: the same request yields the same job.

A job may run more than once (at-least-once execution); exactly one result is committed.

Output (--json): {"job_id", "spec"}; with --wait, the published result.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return UsageError{fmt.Errorf("a command is required after --")}
			}
			jid := domain.NewJobID()
			if id != "" {
				var err error
				if jid, err = parseJobID(id); err != nil {
					return err
				}
			}
			fmt.Fprintf(env.Err, "job_id %s\n", jid)
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Minute)
			defer cancel()
			cl := env.client()
			req := httpapi.SubmitRequest{Image: image, Command: args, Resources: res, TimeoutS: timeout,
				MaxAttempts: maxAttempts, Arch: arch, Env: map[string]string{}}
			for _, e := range envs {
				k, v, ok := strings.Cut(e, "=")
				if !ok {
					return UsageError{fmt.Errorf("--env wants KEY=VALUE")}
				}
				req.Env[k] = v
			}
			for _, in := range inputs {
				name, path, ok := strings.Cut(in, "=")
				if !ok {
					name, path = filepath.Base(in), in
				}
				d, size, err := uploadBlob(ctx, cl, path)
				if err != nil {
					return err
				}
				req.Inputs = append(req.Inputs, httpapi.InputDTO{Name: name, Digest: d.String(), Size: size})
			}
			// Submit is idempotent by job ID (I11): resend the same request while flamed or
			// its stores are unavailable, for up to two minutes.
			var out httpapi.SubmitResponse
			var err error
			for try := 0; ; try++ {
				out, err = cl.Submit(ctx, jid, req)
				retry := errors.Is(err, domain.ErrInfrastructure) || errors.Is(err, domain.ErrOverload)
				if err == nil || !retry || try >= 30 || ctx.Err() != nil {
					break
				}
				fmt.Fprintf(env.Err, "flame: submit %s: %v; resending\n", jid, err)
				time.Sleep(min(time.Duration(try+1)*500*time.Millisecond, 5*time.Second))
			}
			if err != nil {
				return err
			}
			if wait {
				return waitAndPrint(ctx, env, jid)
			}
			if env.JSON {
				return env.printJSON(out)
			}
			fmt.Fprintln(env.Out, out.JobID)
			return nil
		},
	}
	f := c.Flags()
	f.StringVar(&id, "id", "", "resend with this job ID")
	f.StringVar(&image, "image", "", "image NAME:TAG")
	f.StringArrayVar(&inputs, "input", nil, "input NAME=PATH (repeatable)")
	f.StringArrayVar(&envs, "env", nil, "environment KEY=VALUE (repeatable)")
	f.IntVar(&res.VCPUs, "vcpus", 0, "vCPUs (default 1)")
	f.IntVar(&res.MemMiB, "mem-mib", 0, "guest memory MiB (default 256)")
	f.IntVar(&res.ScratchMiB, "scratch-mib", 0, "/work tmpfs MiB (default 128)")
	f.IntVar(&res.OutputMiB, "output-mib", 0, "output cap MiB (default 64)")
	f.IntVar(&res.LogMiB, "log-mib", 0, "console log cap MiB (default 16)")
	f.IntVar(&timeout, "timeout", 0, "run timeout seconds (default 300)")
	f.IntVar(&maxAttempts, "max-attempts", 0, "charged attempts allowed (default 3)")
	f.StringVar(&arch, "arch", "", "any, amd64 or arm64 (default any)")
	f.BoolVar(&wait, "wait", false, "wait for the result")
	_ = c.MarkFlagRequired("image")
	return c
}

func waitAndPrint(ctx context.Context, env *Env, id domain.JobID) error {
	cl := env.client()
	for {
		j, err := cl.Job(ctx, id)
		if err != nil {
			return err
		}
		if j.State == "SUCCEEDED" || j.State == "FAILED" || j.State == "CANCELLED" {
			if env.JSON {
				return env.printJSON(json.RawMessage(j.Result))
			}
			code := "-"
			if j.ExitCode != nil {
				code = fmt.Sprint(*j.ExitCode)
			}
			fmt.Fprintf(env.Out, "%s %s reason=%s exit=%s attempts=%d\n", j.JobID, j.State, j.Reason, code, j.Dispatched)
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func waitCmd(env *Env) *cobra.Command {
	return &cobra.Command{Use: "wait JOB_ID", Short: "Wait until a job is terminal and print its result", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseJobID(args[0])
			if err != nil {
				return err
			}
			return waitAndPrint(cmd.Context(), env, id)
		}}
}

func getCmd(env *Env) *cobra.Command {
	return &cobra.Command{Use: "get JOB_ID", Short: "Show a job, its attempts and why it waits",
		Long: "Output (--json): job_id, state, accepted_at, charged, dispatched, executions, max_attempts, reason, winner, exit_code, wait_reason, spec, result, attempts[].",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseJobID(args[0])
			if err != nil {
				return err
			}
			j, err := env.client().Job(cmd.Context(), id)
			if err != nil {
				return err
			}
			if env.JSON {
				return env.printJSON(j)
			}
			fmt.Fprintf(env.Out, "job %s  %s", j.JobID, j.State)
			if j.WaitReason != "" {
				fmt.Fprintf(env.Out, " (%s)", j.WaitReason)
			}
			fmt.Fprintf(env.Out, "\ncharged %d/%d  dispatched %d  executions %d\n", j.Charged, j.MaxAttempt, j.Dispatched, j.Executions)
			if j.Reason != "" {
				fmt.Fprintf(env.Out, "result: %s", j.Reason)
				if j.ExitCode != nil {
					fmt.Fprintf(env.Out, " exit=%d", *j.ExitCode)
				}
				fmt.Fprintln(env.Out)
			}
			tw := tabwriter.NewWriter(env.Out, 2, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "#\tATTEMPT\tNODE\tSTATE\tREASON")
			for _, a := range j.Attempts {
				fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\n", a.Ordinal, a.AttemptID, a.NodeID[:8], a.State, a.Reason)
			}
			return tw.Flush()
		}}
}

func lsCmd(env *Env) *cobra.Command {
	var limit int
	var after string
	c := &cobra.Command{Use: "ls", Short: "List jobs (by ID)", Long: "Output (--json): jobs[], next.",
		RunE: func(cmd *cobra.Command, args []string) error {
			out, err := env.client().Jobs(cmd.Context(), after, limit)
			if err != nil {
				return err
			}
			if env.JSON {
				return env.printJSON(out)
			}
			tw := tabwriter.NewWriter(env.Out, 2, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "JOB\tSTATE\tREASON\tATTEMPTS\tACCEPTED")
			for _, j := range out.Jobs {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\n", j.JobID, j.State, j.Reason, j.Dispatched, ago(j.AcceptedAt))
			}
			return tw.Flush()
		}}
	c.Flags().IntVar(&limit, "limit", 100, "page size")
	c.Flags().StringVar(&after, "after", "", "list jobs after this ID")
	return c
}

func historyCmd(env *Env) *cobra.Command {
	return &cobra.Command{Use: "history JOB_ID", Short: "Show every transition of a job", Args: cobra.ExactArgs(1),
		Long: "Output (--json): [{at, actor, from, to, reason, attempt_id, node_id}].",
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseJobID(args[0])
			if err != nil {
				return err
			}
			es, err := env.client().Events(cmd.Context(), id)
			if err != nil {
				return err
			}
			if env.JSON {
				return env.printJSON(es)
			}
			tw := tabwriter.NewWriter(env.Out, 2, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "AT\tACTOR\tFROM\tTO\tREASON\tATTEMPT")
			for _, e := range es {
				a := e.AttemptID
				if len(a) > 8 {
					a = a[:8]
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", e.At.Format("15:04:05.000"), e.Actor, e.From, e.To, e.Reason, a)
			}
			return tw.Flush()
		}}
}

func cancelCmd(env *Env) *cobra.Command {
	return &cobra.Command{Use: "cancel JOB_ID", Short: "Cancel a job; prints the published result (which may be a success that won)",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseJobID(args[0])
			if err != nil {
				return err
			}
			res, err := env.client().Cancel(cmd.Context(), id)
			if err != nil {
				return err
			}
			if env.JSON {
				return env.printJSON(res)
			}
			fmt.Fprintf(env.Out, "%s %s (%s)\n", id, res.State, res.Reason)
			return nil
		}}
}

func fetch(ctx context.Context, s *httpapi.SignedDTO) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, s.Method, s.URL, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range s.Headers {
		req.Header.Set(k, v)
	}
	resp, err := blobHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch: transport error")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("fetch: HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<30))
}

func resultCmd(env *Env) *cobra.Command {
	var extract string
	c := &cobra.Command{Use: "result JOB_ID", Short: "Show the committed result; --extract DIR verifies and unpacks output.tar",
		Long: "Output (--json): the result.json document.", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseJobID(args[0])
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			r, err := env.client().Result(ctx, id)
			if err != nil {
				return err
			}
			res, err := domain.DecodeResult(r.Result)
			if err != nil {
				return err
			}
			if env.JSON {
				if err := env.printJSON(res); err != nil {
					return err
				}
			} else {
				code := "-"
				if res.ExitCode != nil {
					code = fmt.Sprint(*res.ExitCode)
				}
				fmt.Fprintf(env.Out, "%s %s reason=%s exit=%s charged=%d executions=%d\n", id, res.State, res.Reason, code, res.ChargedAttempts, res.Executions)
			}
			if extract == "" {
				return nil
			}
			if r.Output == nil || res.OutputDigest == nil {
				return fmt.Errorf("job has no committed output")
			}
			b, err := fetch(ctx, r.Output)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(b)
			if hex.EncodeToString(sum[:]) != res.OutputDigest.Hex() {
				return fmt.Errorf("output.tar does not hash to the result's digest")
			}
			n, err := countEntries(b)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(extract, 0o755); err != nil {
				return err
			}
			if err := guestio.ExtractTar(b, n, extract, guestio.DefaultLimits()); err != nil {
				return err
			}
			if !env.JSON {
				fmt.Fprintf(env.Out, "extracted %d entries to %s (sha256 verified)\n", n, extract)
			}
			return nil
		}}
	c.Flags().StringVar(&extract, "extract", "", "verify and unpack output.tar into DIR")
	return c
}

func countEntries(b []byte) (uint32, error) {
	tr := tar.NewReader(bytes.NewReader(b))
	var n uint32
	for {
		_, err := tr.Next()
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return 0, fmt.Errorf("output.tar: %w", err)
		}
		n++
	}
}

func logsCmd(env *Env) *cobra.Command {
	var follow bool
	var every time.Duration
	c := &cobra.Command{Use: "logs JOB_ID", Args: cobra.ExactArgs(1),
		Short: "Print the console log of the result's attempt; -f follows a running job",
		Long: `Without -f: the console log of the attempt the result names (or the last attempt).
With -f: follows the job's current attempt as its segments are uploaded (every ~2 s while
the VM runs) and exits once the job is decided and every segment is printed. If the job
moves to a new attempt, a marker line goes to stderr and the new attempt is followed
from its start. Bytes printed are exactly the uploaded segments, in order.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseJobID(args[0])
			if err != nil {
				return err
			}
			if follow {
				return followLogs(cmd.Context(), env, id, every)
			}
			r, err := env.client().Result(cmd.Context(), id)
			if err != nil {
				return err
			}
			for i := range r.Logs {
				b, err := fetch(cmd.Context(), &r.Logs[i])
				if err != nil {
					return err
				}
				if _, err := env.Out.Write(b); err != nil {
					return err
				}
			}
			return nil
		}}
	c.Flags().BoolVarP(&follow, "follow", "f", false, "follow a running job")
	c.Flags().DurationVar(&every, "poll", 500*time.Millisecond, "poll interval with -f")
	return c
}

func terminalState(s string) bool { return s == "SUCCEEDED" || s == "FAILED" || s == "CANCELLED" }

// followLogs prints an attempt's segments as they appear (PLAN.md slice 6).
func followLogs(ctx context.Context, env *Env, id domain.JobID, every time.Duration) error {
	cl := env.client()
	var cur domain.AttemptID
	next := 0
	for {
		j, err := cl.Job(ctx, id)
		if err != nil {
			return err
		}
		target := j.Winner
		if target == "" {
			best := -1
			for _, a := range j.Attempts {
				if a.Ordinal > best {
					best, target = a.Ordinal, a.AttemptID
				}
			}
		}
		if target != "" && target != cur.String() {
			aid, err := domain.ParseAttemptID(target)
			if err != nil {
				return err
			}
			if !cur.IsZero() {
				fmt.Fprintf(env.Err, "--- now following attempt %s\n", aid)
			}
			cur, next = aid, 0
		}
		progressed := false
		if !cur.IsZero() {
			segs, err := cl.LogSegments(ctx, id, cur, next)
			if err != nil {
				return err
			}
			for i := range segs {
				if segs[i].Seq != next+1 {
					break // a gap: wait for the missing segment
				}
				b, err := fetch(ctx, &segs[i].Get)
				if err != nil {
					return err
				}
				if _, err := env.Out.Write(b); err != nil {
					return err
				}
				next, progressed = segs[i].Seq, true
			}
		}
		if terminalState(j.State) && !progressed {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(every):
		}
	}
}
