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
	"strconv"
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
	var waitTimeout time.Duration
	c := &cobra.Command{
		Use:   "submit --image NAME:TAG [--input NAME=PATH]... -- COMMAND [ARGS...]",
		Short: "Submit a job (prints its ID to stderr before sending; resend with --id)",
		Long: `Submit a job. The job ID is generated before the first send and printed to stderr,
so an interrupted submit can be repeated with --id: the same request yields the same job.

A job may run more than once (at-least-once execution); exactly one result is committed.

With --wait, waits until the job is terminal (no limit unless --wait-timeout is given),
prints its result and exits with the code of the job's state (below). Uploading the
inputs and sending the job are bounded by 10 minutes, the wait is not.

Output (--json): {"job_id", "spec"}; with --wait, the published result.

` + ExitCodesHelp,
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
			if waitTimeout < 0 {
				return UsageError{fmt.Errorf("--wait-timeout must not be negative")}
			}
			if waitTimeout > 0 && !wait {
				return UsageError{fmt.Errorf("--wait-timeout needs --wait")}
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
			out, err := resend(ctx, env, "submit "+jid.String(), func() (httpapi.SubmitResponse, error) {
				return cl.Submit(ctx, jid, req)
			})
			if err != nil {
				return err
			}
			if wait {
				// The wait has its own bound (none by default), not the upload's (N6).
				return waitAndPrint(cmd.Context(), env, jid, waitTimeout)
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
	f.StringVar(&arch, "arch", "", "any or amd64 (default any)")
	f.BoolVar(&wait, "wait", false, "wait until the job is terminal and exit with its state's code")
	f.DurationVar(&waitTimeout, "wait-timeout", 0, "with --wait: give up after this long (exit 4); 0 waits until the job is terminal")
	_ = c.MarkFlagRequired("image")
	return c
}

// resend sends one idempotent request again while flamed or its stores are unavailable
// or overloaded, for up to 30 tries (about two minutes), as submit always has; any other
// answer is final. Submit is idempotent by job ID (I11), cancel by its published result.
func resend[T any](ctx context.Context, env *Env, what string, call func() (T, error)) (T, error) {
	var out T
	var err error
	for try := 0; ; try++ {
		out, err = call()
		retry := errors.Is(err, domain.ErrInfrastructure) || errors.Is(err, domain.ErrOverload)
		if err == nil || !retry || try >= 30 || ctx.Err() != nil {
			return out, err
		}
		fmt.Fprintf(env.Err, "flame: %s: %v; resending\n", what, err)
		select {
		case <-ctx.Done():
			return out, err
		case <-time.After(min(time.Duration(try+1)*500*time.Millisecond, 5*time.Second)):
		}
	}
}

// stateExit is the exit for a terminal job state: nil for SUCCEEDED, ExitFailed or
// ExitCancelled otherwise (N6).
func stateExit(id domain.JobID, state, reason string) error {
	switch state {
	case string(domain.JobSucceeded):
		return nil
	case string(domain.JobFailed):
		return ExitError{ExitFailed, fmt.Errorf("job %s FAILED (%s)", id, reason)}
	case string(domain.JobCancelled):
		return ExitError{ExitCancelled, fmt.Errorf("job %s CANCELLED", id)}
	}
	return ExitError{ExitNotTerminal, fmt.Errorf("job %s is %s, not terminal", id, state)}
}

func exitText(c *int32) string {
	if c == nil {
		return "-"
	}
	return fmt.Sprint(*c)
}

// failureText says why a failed job failed: its final charged attempt, that attempt's
// reason and its command's exit code (D41). It never says "exit=": a failed job has no
// exit status of its own, and a command that exited 0 can still fail its attempt
// (output_too_large, for example). A result written before D41 names no attempt.
func failureText(r domain.Result) string {
	if r.FinalAttemptID == nil {
		return "final_attempt=- (the result predates it; see flame job get)"
	}
	return fmt.Sprintf("final_attempt=%s attempt_reason=%s attempt_exit_code=%s", r.FinalAttemptID,
		r.FinalAttemptReason, exitText(r.FinalAttemptExitCode))
}

// waitAndPrint polls the job until it is terminal, prints its result and returns the
// state's exit (stateExit). timeout > 0 bounds the wait (ExitNotTerminal when it runs
// out); 0 waits until the job is terminal. Infrastructure errors while polling are
// retried for as long as the wait lasts: a restarting flamed does not end the wait.
func waitAndPrint(ctx context.Context, env *Env, id domain.JobID, timeout time.Duration) error {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	cl := env.client()
	warned := false
	for {
		j, err := cl.Job(ctx, id)
		switch {
		case err == nil && terminalState(j.State):
			res, derr := domain.DecodeResult(j.Result)
			if derr != nil {
				return fmt.Errorf("job %s: stored result unreadable: %w", id, derr)
			}
			if env.JSON {
				if err := env.printJSON(json.RawMessage(j.Result)); err != nil {
					return err
				}
			} else if res.State == domain.JobFailed {
				fmt.Fprintf(env.Out, "%s %s reason=%s attempts=%d %s\n", j.JobID, j.State, j.Reason, j.Dispatched, failureText(res))
			} else {
				fmt.Fprintf(env.Out, "%s %s reason=%s exit=%s attempts=%d\n", j.JobID, j.State, j.Reason, exitText(j.ExitCode), j.Dispatched)
			}
			return stateExit(id, j.State, j.Reason)
		case err == nil:
		case ctx.Err() != nil:
		case errors.Is(err, domain.ErrInfrastructure) || errors.Is(err, domain.ErrOverload):
			if !warned {
				fmt.Fprintf(env.Err, "flame: wait %s: %v; still waiting\n", id, err)
				warned = true
			}
		default:
			return err
		}
		select {
		case <-ctx.Done():
			if timeout > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) {
				state := "not terminal"
				if err == nil {
					state = j.State
				}
				return ExitError{ExitNotTerminal, fmt.Errorf("job %s is still %s after %s", id, state, timeout)}
			}
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func waitCmd(env *Env) *cobra.Command {
	var timeout time.Duration
	c := &cobra.Command{Use: "wait JOB_ID", Short: "Wait until a job is terminal, print its result and exit with its state's code",
		Long: "Waits until the job is terminal (no limit unless --timeout is given) and prints its result.\n" +
			"Output (--json): the result.json document.\n\n" + ExitCodesHelp,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseJobID(args[0])
			if err != nil {
				return err
			}
			if timeout < 0 {
				return UsageError{fmt.Errorf("--timeout must not be negative")}
			}
			return waitAndPrint(cmd.Context(), env, id, timeout)
		}}
	c.Flags().DurationVar(&timeout, "timeout", 0, "give up after this long (exit 4); 0 waits until the job is terminal")
	return c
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
				if res, err := domain.DecodeResult(j.Result); err == nil && res.State == domain.JobFailed {
					fmt.Fprintf(env.Out, " %s", failureText(res))
				} else if j.ExitCode != nil {
					fmt.Fprintf(env.Out, " exit=%d", *j.ExitCode)
				}
				fmt.Fprintln(env.Out)
			}
			tw := tabwriter.NewWriter(env.Out, 2, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "#\tATTEMPT\tNODE\tSTATE\tREASON\tEXIT")
			for _, a := range j.Attempts {
				fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\n", a.Ordinal, a.AttemptID, a.NodeID[:8], a.State, a.Reason, exitText(a.ExitCode))
			}
			return tw.Flush()
		}}
}

func lsCmd(env *Env) *cobra.Command {
	var limit int
	var after, state string
	c := &cobra.Command{Use: "ls", Short: "List jobs by ID, optionally in one state",
		Long: `Lists jobs in job ID order (oldest first), one page of --limit at a time; pass the
printed "next" ID as --after for the following page. --state keeps only jobs in that
state (PENDING, RUNNING, FINALIZING, SUCCEEDED, FAILED, CANCELLED or ADMITTING),
filtered by flamed.

Output (--json): jobs[], next.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			state = strings.ToUpper(state)
			out, err := env.client().JobsInState(cmd.Context(), state, after, limit)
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
			if err := tw.Flush(); err != nil {
				return err
			}
			if out.Next != "" {
				fmt.Fprintf(env.Err, "next: %s (more with --after %s)\n", out.Next, out.Next)
			}
			return nil
		}}
	c.Flags().IntVar(&limit, "limit", 100, "page size (1-500)")
	c.Flags().StringVar(&after, "after", "", "list jobs after this ID")
	c.Flags().StringVar(&state, "state", "", "only jobs in this state")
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
				a := e.AttemptID // in full: it is what --attempt takes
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
			ctx := cmd.Context()
			cl := env.client()
			// Cancel is idempotent (it returns the published result), so a lost reply or
			// an unavailable flamed is answered by sending it again, as submit is
			// (PLAN.md section 13.1).
			res, err := resend(ctx, env, "cancel "+id.String(), func() (domain.Result, error) {
				return cl.Cancel(ctx, id)
			})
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

// jobResult reads a terminal job's result. A job that exists and is not terminal is
// answered 409 not_terminal (N6, edge 8): the command says the job is still running and
// exits ExitNotTerminal.
func jobResult(ctx context.Context, env *Env, id domain.JobID, hint string) (httpapi.ResultResponse, error) {
	r, err := env.client().Result(ctx, id)
	var ae *httpapi.APIError
	if errors.As(err, &ae) && ae.Body.Code == "not_terminal" {
		return r, ExitError{ExitNotTerminal, fmt.Errorf("job %s is still running and has no result yet (%s); %s", id, ae.Body.Message, hint)}
	}
	return r, err
}

// resolveAttempt turns --attempt into an attempt ID: a full attempt ID (any attempt
// whose files exist, row or no row), an ordinal ("2" or "#2") or a unique prefix of one
// of the job's attempt IDs, both looked up in the job's attempt rows.
func resolveAttempt(ctx context.Context, env *Env, id domain.JobID, arg string) (domain.AttemptID, error) {
	if aid, err := domain.ParseAttemptID(arg); err == nil {
		return aid, nil
	}
	j, err := env.client().Job(ctx, id)
	if err != nil {
		return domain.AttemptID{}, err
	}
	if n, err := strconv.Atoi(strings.TrimPrefix(arg, "#")); err == nil {
		for _, a := range j.Attempts {
			if a.Ordinal == n {
				return domain.ParseAttemptID(a.AttemptID)
			}
		}
		return domain.AttemptID{}, fmt.Errorf("job %s has no attempt #%d in this epoch (flame job get %s lists them)", id, n, id)
	}
	var hits []httpapi.AttemptDTO
	for _, a := range j.Attempts {
		if arg != "" && strings.HasPrefix(a.AttemptID, strings.ToLower(arg)) {
			hits = append(hits, a)
		}
	}
	switch len(hits) {
	case 0:
		return domain.AttemptID{}, fmt.Errorf("job %s has no attempt matching %q (flame job get %s lists them)", id, arg, id)
	case 1:
		return domain.ParseAttemptID(hits[0].AttemptID)
	}
	var names []string
	for _, a := range hits {
		names = append(names, fmt.Sprintf("#%d %s", a.Ordinal, a.AttemptID))
	}
	return domain.AttemptID{}, UsageError{fmt.Errorf("%q matches %d attempts of job %s: %s", arg, len(hits), id, strings.Join(names, ", "))}
}

// attemptFiles resolves --attempt and returns signed GETs for that attempt's files.
func attemptFiles(ctx context.Context, env *Env, id domain.JobID, arg string) (httpapi.AttemptFilesResponse, error) {
	aid, err := resolveAttempt(ctx, env, id, arg)
	if err != nil {
		return httpapi.AttemptFilesResponse{}, err
	}
	return env.client().AttemptFiles(ctx, id, aid)
}

// verifyExtract checks payload against digest and unpacks it into dir.
func verifyExtract(env *Env, b []byte, digest domain.Digest, dir string) error {
	sum := sha256.Sum256(b)
	if hex.EncodeToString(sum[:]) != digest.Hex() {
		return fmt.Errorf("output.tar does not hash to the recorded digest")
	}
	n, err := countEntries(b)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := guestio.ExtractTar(b, n, dir, guestio.DefaultLimits()); err != nil {
		return err
	}
	if !env.JSON {
		fmt.Fprintf(env.Out, "extracted %d entries to %s (sha256 verified)\n", n, dir)
	}
	return nil
}

func resultCmd(env *Env) *cobra.Command {
	var extract, attempt string
	c := &cobra.Command{Use: "result JOB_ID", Short: "Show the committed result (exit code by job state); --extract DIR verifies and unpacks output.tar",
		Long: `Shows the job's committed result and exits with the code of its state (below). A
failed job's result names its final attempt, that attempt's reason and its command's
exit code. --extract DIR verifies the winner's output.tar against the result's digest
and unpacks it.

--attempt ID|#N|PREFIX shows one attempt's outcome instead (an attempt ID as printed by
flame job get or flame job history, an ordinal, or a unique ID prefix), for any attempt
whose files are stored, running or finished, winner or not; with --extract it unpacks
that attempt's output.tar after checking it against the attempt's own outcome.json
(this is how to read a failed attempt's out/). With --attempt the exit code is 0 when
the attempt's files were read.

Output (--json): the result.json document; with --attempt, the attempt's outcome.json.

` + ExitCodesHelp, Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseJobID(args[0])
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if attempt != "" {
				return attemptResult(ctx, env, id, attempt, extract)
			}
			r, err := jobResult(ctx, env, id, "flame job wait "+id.String()+" waits for it")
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
			} else if res.State == domain.JobFailed {
				fmt.Fprintf(env.Out, "%s %s reason=%s charged=%d executions=%d %s\n", id, res.State, res.Reason, res.ChargedAttempts, res.Executions, failureText(res))
			} else {
				fmt.Fprintf(env.Out, "%s %s reason=%s exit=%s charged=%d executions=%d\n", id, res.State, res.Reason, exitText(res.ExitCode), res.ChargedAttempts, res.Executions)
			}
			if extract != "" {
				if r.Output == nil || res.OutputDigest == nil {
					msg := fmt.Sprintf("job %s %s with no committed output", id, res.State)
					if res.FinalAttemptID != nil {
						msg += fmt.Sprintf("; its final attempt's output: flame job result %s --attempt %s --extract %s", id, res.FinalAttemptID, extract)
					}
					code := ExitFailure
					var ee ExitError
					if errors.As(stateExit(id, string(res.State), res.Reason), &ee) {
						code = ee.Code
					}
					return ExitError{code, errors.New(msg)}
				}
				b, err := fetch(ctx, r.Output)
				if err != nil {
					return err
				}
				if err := verifyExtract(env, b, *res.OutputDigest, extract); err != nil {
					return err
				}
			}
			return stateExit(id, string(res.State), res.Reason)
		}}
	c.Flags().StringVar(&extract, "extract", "", "verify and unpack output.tar into DIR")
	c.Flags().StringVar(&attempt, "attempt", "", "show this attempt's outcome instead: an attempt ID, #N or a unique prefix")
	return c
}

// attemptResult prints one attempt's outcome and, with extract, unpacks its output.tar.
func attemptResult(ctx context.Context, env *Env, id domain.JobID, arg, extract string) error {
	f, err := attemptFiles(ctx, env, id, arg)
	if err != nil {
		return err
	}
	if f.Outcome == nil {
		return fmt.Errorf("attempt %s of job %s has no outcome.json: it has not finished, or its node was lost before it reported (flame job logs %s --attempt %s shows its console)",
			f.AttemptID, id, id, f.AttemptID)
	}
	b, err := fetch(ctx, f.Outcome)
	if err != nil {
		return err
	}
	o, err := domain.DecodeOutcome(b)
	if err != nil {
		return fmt.Errorf("attempt %s: outcome.json unreadable: %w", f.AttemptID, err)
	}
	if o.JobID != id || o.AttemptID.String() != f.AttemptID {
		return fmt.Errorf("attempt %s: outcome.json names another attempt", f.AttemptID)
	}
	if env.JSON {
		if err := env.printJSON(o); err != nil {
			return err
		}
	} else {
		out := "-"
		if o.OutputDigest != nil {
			out = fmt.Sprintf("%d bytes", o.OutputLen)
		}
		fmt.Fprintf(env.Out, "%s attempt %s %s reason=%s exit_code=%s output=%s log_segments=%d\n", id, o.AttemptID, o.State, o.Reason, exitText(o.ExitCode), out, o.LogSegments)
	}
	if extract == "" {
		return nil
	}
	if f.Output == nil || o.OutputDigest == nil {
		return fmt.Errorf("attempt %s committed no output", f.AttemptID)
	}
	pb, err := fetch(ctx, f.Output)
	if err != nil {
		return err
	}
	return verifyExtract(env, pb, *o.OutputDigest, extract)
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
	var attempt string
	c := &cobra.Command{Use: "logs JOB_ID", Args: cobra.ExactArgs(1),
		Short: "Print the console log of the result's attempt, of --attempt, or follow a running job with -f",
		Long: `Without -f: the console log of the attempt the result keeps (the winner, or a failed
job's final attempt). A job that is still running has no result yet: the command says so
and exits 4; use -f, or --attempt.
--attempt ID|#N|PREFIX: the console log of that attempt (an attempt ID as printed by
flame job get or flame job history, an ordinal, or a unique ID prefix), for any attempt
whose files are stored, running or finished.
With -f: follows the job's current attempt as its segments are uploaded (every ~2 s while
the VM runs) and exits once the job is decided and every segment is printed. If the job
moves to a new attempt, a marker line goes to stderr and the new attempt is followed
from its start. Bytes printed are exactly the uploaded segments, in order.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseJobID(args[0])
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if follow {
				if attempt != "" {
					return UsageError{fmt.Errorf("-f follows the job's current attempt; it does not take --attempt")}
				}
				return followLogs(ctx, env, id, every)
			}
			var logs []httpapi.SignedDTO
			if attempt != "" {
				f, err := attemptFiles(ctx, env, id, attempt)
				if err != nil {
					return err
				}
				logs = f.Logs
			} else {
				r, err := jobResult(ctx, env, id, "flame job logs -f "+id.String()+" follows it")
				if err != nil {
					return err
				}
				logs = r.Logs
			}
			for i := range logs {
				b, err := fetch(ctx, &logs[i])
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
	c.Flags().StringVar(&attempt, "attempt", "", "print this attempt's log: an attempt ID, #N or a unique prefix")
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
