package cli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/objstore"
	"github.com/nickstrad/flamethrower/internal/pgstore"
	"github.com/nickstrad/flamethrower/internal/secret"
)

// auditCmd is the harness oracle for slices 2–4 (PLAN.md section 8): it reads Postgres and
// the bucket directly, never through flamed, and checks every job against the commit
// rule (I4, I11, I13). Configuration is flamed's: FLAME_PG_URL, FLAME_PG_SCHEMA,
// FLAME_S3_ENDPOINT, FLAME_S3_BUCKET, FLAME_S3_PREFIX, FLAME_S3_ACCESS_KEY,
// FLAME_S3_SECRET_KEY.
func auditCmd(env *Env) *cobra.Command {
	var expectFile string
	var requireTerminal, blobs bool
	c := &cobra.Command{Use: "audit", Args: cobra.NoArgs,
		Short: "Check every job's row against the bucket (harness oracle); prints PASS/FAIL per job",
		Long: `For each job row: the spec exists; no row is ADMITTING or FINALIZING; a terminal row has
result.json whose bytes equal the recorded decision and whose state matches; a
non-terminal row has no result.json; a winner was granted by flamed, its outcome.json
exists, says SUCCEEDED and matches the result; output.tar hashes to the digest; charged
attempts never exceed max_attempts. Bucket-wide: one spec object per row, and no
result object without a row. --expect FILE holds lines "JOB_ID STATE [sha256:PAYLOAD|-]".`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Minute)
			defer cancel()
			a, err := openAudit(ctx)
			if err != nil {
				return err
			}
			defer a.st.Close()
			exp, err := readExpect(expectFile)
			if err != nil {
				return err
			}
			bad, err := a.run(ctx, env, exp, requireTerminal)
			if err != nil {
				return err
			}
			if blobs {
				nb, err := a.checkBlobs(ctx, env)
				if err != nil {
					return err
				}
				bad += nb
			}
			if bad > 0 {
				fmt.Fprintf(env.Out, "AUDIT: FAIL (%d problems)\n", bad)
				return fmt.Errorf("audit failed")
			}
			fmt.Fprintln(env.Out, "AUDIT: PASS")
			return nil
		}}
	c.Flags().StringVar(&expectFile, "expect", "", "expectations file")
	c.Flags().BoolVar(&requireTerminal, "require-terminal", true, "every job must be terminal")
	c.Flags().BoolVar(&blobs, "blobs", false, "also read back every blob each spec and image manifest names and check its digest")
	return c
}

type expectation struct{ state, sha string }

func readExpect(path string) (map[string]expectation, error) {
	m := map[string]expectation{}
	if path == "" {
		return m, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) < 2 || strings.HasPrefix(fs[0], "#") {
			continue
		}
		e := expectation{state: fs[1]}
		if len(fs) > 2 && fs[2] != "-" {
			e.sha = fs[2]
		}
		m[fs[0]] = e
	}
	return m, sc.Err()
}

type auditor struct {
	st  *pgstore.Store
	obj objstore.Store
}

func openAudit(ctx context.Context) (*auditor, error) {
	pg, err := secret.Get("FLAME_PG_URL")
	if err != nil {
		return nil, err
	}
	ak, err := secret.Get("FLAME_S3_ACCESS_KEY")
	if err != nil {
		return nil, err
	}
	sk, err := secret.Get("FLAME_S3_SECRET_KEY")
	if err != nil {
		return nil, err
	}
	st, err := pgstore.Open(ctx, pgstore.Config{URL: pg, Schema: os.Getenv("FLAME_PG_SCHEMA")})
	if err != nil {
		return nil, err
	}
	s3, err := objstore.NewS3(ctx, objstore.S3Config{Endpoint: envOr("FLAME_S3_ENDPOINT", "http://127.0.0.1:28333"),
		Region: envOr("FLAME_S3_REGION", "us-east-1"), Bucket: envOr("FLAME_S3_BUCKET", "flamethrower"),
		Prefix: os.Getenv("FLAME_S3_PREFIX"), AccessKey: ak, SecretKey: sk})
	if err != nil {
		st.Close()
		return nil, err
	}
	return &auditor{st: st, obj: s3}, nil
}

func (a *auditor) listAll(ctx context.Context, prefix string) ([]string, error) {
	var keys []string
	after := ""
	for {
		page, next, err := a.obj.List(ctx, prefix, after, 1000)
		if err != nil {
			return nil, err
		}
		for _, i := range page {
			keys = append(keys, i.Key)
		}
		if next == "" || len(page) == 0 {
			return keys, nil
		}
		after = next
	}
}

func (a *auditor) run(ctx context.Context, env *Env, exp map[string]expectation, requireTerminal bool) (int, error) {
	var rows []control.JobRow
	after := ""
	for {
		page, err := a.st.ListJobs(ctx, after, 500)
		if err != nil {
			return 0, err
		}
		rows = append(rows, page...)
		if len(page) < 500 {
			break
		}
		after = page[len(page)-1].JobID.String()
	}
	keys, err := a.listAll(ctx, "jobs/")
	if err != nil {
		return 0, err
	}
	specs, results := map[string]bool{}, map[string]bool{}
	for _, k := range keys {
		pk, err := domain.ParseKey(k)
		if err != nil {
			continue
		}
		switch pk.Kind {
		case domain.KeySpec:
			specs[pk.Job.String()] = true
		case domain.KeyResult:
			results[pk.Job.String()] = true
		}
	}
	bad := 0
	seen := map[string]bool{}
	for _, row := range rows {
		id := row.JobID.String()
		seen[id] = true
		probs := a.checkJob(ctx, row, specs[id], results[id], requireTerminal)
		if e, ok := exp[id]; ok {
			if string(row.State) != e.state {
				probs = append(probs, fmt.Sprintf("state %s, expected %s", row.State, e.state))
			}
			if e.sha != "" {
				if r, err := domain.DecodeResult(row.Decision); err != nil || r.OutputDigest == nil || r.OutputDigest.String() != e.sha {
					probs = append(probs, "output digest differs from the fixture "+e.sha)
				}
			}
		}
		status := "PASS"
		if len(probs) > 0 {
			status = "FAIL"
			bad += len(probs)
		}
		fmt.Fprintf(env.Out, "  %s %s %-10s %s\n", status, id, row.State, strings.Join(probs, "; "))
	}
	for id := range exp {
		if !seen[id] {
			fmt.Fprintf(env.Out, "  FAIL %s missing: expected job has no row\n", id)
			bad++
		}
	}
	var orphans []string
	for id := range specs {
		if !seen[id] {
			orphans = append(orphans, "spec "+id)
		}
	}
	for id := range results {
		if !seen[id] {
			orphans = append(orphans, "result "+id)
		}
	}
	sort.Strings(orphans)
	for _, o := range orphans {
		fmt.Fprintf(env.Out, "  FAIL bucket object with no row: %s\n", o)
		bad++
	}
	fmt.Fprintf(env.Out, "  jobs=%d specs=%d results=%d\n", len(rows), len(specs), len(results))
	return bad, nil
}

func (a *auditor) checkJob(ctx context.Context, row control.JobRow, hasSpec, hasResult, requireTerminal bool) []string {
	var p []string
	if !hasSpec {
		p = append(p, "no spec.json")
	}
	switch row.State {
	case domain.JobAdmitting, domain.JobFinalizing:
		p = append(p, "left in "+string(row.State))
	}
	if !row.State.Terminal() {
		if requireTerminal {
			p = append(p, "not terminal")
		}
		if hasResult {
			p = append(p, "result.json exists for a non-terminal row")
		}
		return p
	}
	if row.MaxAttempts > 0 && row.Charged > row.MaxAttempts {
		p = append(p, fmt.Sprintf("charged %d > max_attempts %d", row.Charged, row.MaxAttempts))
	}
	rb, _, err := a.obj.Get(ctx, domain.ResultKey(row.JobID).String(), 1<<20)
	if err != nil {
		return append(p, "result.json unreadable: "+err.Error())
	}
	if !bytes.Equal(rb, row.Decision) {
		p = append(p, "result.json bytes differ from the recorded decision")
	}
	r, err := domain.DecodeResult(rb)
	if err != nil {
		return append(p, "result.json invalid: "+err.Error())
	}
	if r.State != row.State || r.JobID != row.JobID {
		p = append(p, fmt.Sprintf("result says %s for %s", r.State, r.JobID))
	}
	if r.WinningAttempt == nil {
		if r.State == domain.JobSucceeded {
			p = append(p, "succeeded without a winner")
		}
		return p
	}
	atts, err := a.st.JobAttempts(ctx, row.JobID)
	if err != nil {
		return append(p, "attempts unreadable: "+err.Error())
	}
	granted := false
	for _, at := range atts {
		granted = granted || at.AttemptID == *r.WinningAttempt
	}
	// A result from an earlier epoch (the database was rebuilt) names an attempt this
	// database never saw; its outcome and output are still checked below.
	cur, eerr := a.st.Epoch(ctx)
	if !granted && (eerr != nil || r.Epoch == cur) {
		p = append(p, "winner "+r.WinningAttempt.String()+" was never granted")
	}
	ob, _, err := a.obj.Get(ctx, domain.OutcomeKey(row.JobID, *r.WinningAttempt).String(), 1<<20)
	if err != nil {
		return append(p, "winner outcome.json unreadable: "+err.Error())
	}
	o, err := domain.DecodeOutcome(ob)
	if err != nil {
		return append(p, "winner outcome.json invalid: "+err.Error())
	}
	if o.State != domain.AttemptSucceeded || o.AttemptID != *r.WinningAttempt || o.JobID != row.JobID {
		p = append(p, "winner outcome does not say SUCCEEDED for this attempt")
	}
	if r.OutputDigest == nil || o.OutputDigest == nil || *r.OutputDigest != *o.OutputDigest {
		return append(p, "result and outcome output digests differ")
	}
	if (r.ExitCode == nil) != (o.ExitCode == nil) || (r.ExitCode != nil && *r.ExitCode != *o.ExitCode) {
		p = append(p, "result and outcome exit codes differ")
	}
	rc, _, err := a.obj.GetStream(ctx, domain.OutputKey(row.JobID, *r.WinningAttempt).String())
	if err != nil {
		return append(p, "output.tar unreadable: "+err.Error())
	}
	defer rc.Close()
	h := sha256.New()
	if _, err := io.Copy(h, rc); err != nil {
		return append(p, "output.tar read: "+err.Error())
	}
	if got := "sha256:" + hex.EncodeToString(h.Sum(nil)); got != r.OutputDigest.String() {
		p = append(p, "output.tar hashes to "+got+", not the outcome digest")
	}
	return p
}

// bucketLsCmd prints the object keys under a prefix with their sizes (harness view).
func bucketLsCmd(env *Env) *cobra.Command {
	return &cobra.Command{Use: "bucket-ls [PREFIX]", Args: cobra.MaximumNArgs(1),
		Short: "List bucket keys under PREFIX (relative to FLAME_S3_PREFIX)",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openAudit(cmd.Context())
			if err != nil {
				return err
			}
			defer a.st.Close()
			prefix := ""
			if len(args) == 1 {
				prefix = args[0]
			}
			after := ""
			for {
				page, next, err := a.obj.List(cmd.Context(), prefix, after, 1000)
				if err != nil {
					return err
				}
				for _, i := range page {
					fmt.Fprintf(env.Out, "%10d  %s\n", i.Size, i.Key)
				}
				if next == "" || len(page) == 0 {
					return nil
				}
				after = next
			}
		}}
}

// checkBlobs reads back, blob by blob, everything each spec and image manifest names.
func (a *auditor) checkBlobs(ctx context.Context, env *Env) (int, error) {
	want := map[domain.Digest]string{}
	add := func(m domain.Manifest, by string) {
		for _, x := range m.Archs {
			want[x.Kernel], want[x.Rootfs] = by, by
		}
	}
	imgs, err := a.listAll(ctx, "images/")
	if err != nil {
		return 0, err
	}
	bad := 0
	for _, k := range imgs {
		b, _, err := a.obj.Get(ctx, k, 1<<20)
		m, derr := domain.DecodeManifest(b)
		if err != nil || derr != nil {
			fmt.Fprintf(env.Out, "  FAIL manifest %s unreadable\n", k)
			bad++
			continue
		}
		add(m, k)
	}
	jobs, err := a.listAll(ctx, "jobs/")
	if err != nil {
		return 0, err
	}
	for _, k := range jobs {
		pk, err := domain.ParseKey(k)
		if err != nil || pk.Kind != domain.KeySpec {
			continue
		}
		b, _, err := a.obj.Get(ctx, k, domain.MaxSpecBytes)
		sp, derr := domain.DecodeSpec(b)
		if err != nil || derr != nil {
			fmt.Fprintf(env.Out, "  FAIL spec %s unreadable\n", k)
			bad++
			continue
		}
		add(sp.Image, k)
		for _, in := range sp.Inputs {
			want[in.Digest] = k
		}
	}
	for d, by := range want {
		rc, _, err := a.obj.GetStream(ctx, domain.BlobKey(d).String())
		if err != nil {
			fmt.Fprintf(env.Out, "  FAIL blob %s (named by %s): %v\n", d, by, err)
			bad++
			continue
		}
		h := sha256.New()
		_, err = io.Copy(h, rc)
		rc.Close()
		if got := "sha256:" + hex.EncodeToString(h.Sum(nil)); err != nil || got != d.String() {
			fmt.Fprintf(env.Out, "  FAIL blob %s reads back as %s\n", d, got)
			bad++
		}
	}
	fmt.Fprintf(env.Out, "  blobs read back and verified: %d (%d failed)\n", len(want), bad)
	return bad, nil
}
