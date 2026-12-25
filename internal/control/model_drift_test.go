// Story: the model is the specification, so when the code's state space moves, the model
// must move with it, or this test fails.
//
// What these tests prove: every job state and attempt state declared in internal/domain,
// every node state declared in internal/control, every crash point the control plane
// names (s.crash("...") in its non-test files), every objstore.Op and every method of
// the control.Store interface is accounted for by the model property: states are in
// its transition tables (jobNext, attNext) or the node states it compares, and each is a
// coverage requirement (model_coverage_int_test.go), so a new state the model never
// reaches fails the model's coverage verdict; crash points are in controlCrashPoints and
// each one is drawn and must be hit; operations are drawn (disruptOps) or listed in
// notModelledOps with where they are exercised; Store methods are listed in
// storeMethods with the model action that calls them or the reason none does. It also
// fails when one of those lists names something the code no longer has, so the lists
// cannot rot into decoration. The negative leg (TestModelDriftGuardCatchesDrift) shows
// the comparison fails on a planted state, crash point, operation and Store method, and
// TestDriftScannerRefusesWhatItCannotRead that the scanner fails on a crash point or a
// state it cannot read (a named constant) instead of missing it.
// How they probe: go/parser over the package sources; no database.
// What they do not prove: that the model's transitions for a state are right (the
// model property and review against PLAN.md sections 2.2-2.4 do that), or anything
// about internal/agent (its own property guards it).
package control_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/objstore"
)

// storeMethods: every control.Store method and the model action that reaches it, or
// "not modelled: <why>".
var storeMethods = map[string]string{
	"Ping": "not modelled: health only", "Epoch": "restart (Start)", "EnsureEpoch": "restart (Start)",
	"AdmitIntent": "submit", "ConfirmAdmitted": "submit", "DropAdmitting": "submit (conflict)",
	"ExpiredAdmitting": "reaper (after a disrupted submit)", "GetJob": "cancel, complete, GetJob (I5)",
	"ListJobs": "read", "JobAttempts": "read", "GetAttempt": "complete", "DecideIntent": "complete, cancel, reaper",
	"ReplaceDecision": "not modelled: the bucket differs from the row only after a lost database (rebuild_int_test.go)",
	"ConfirmTerminal": "complete, cancel, reaper, restart", "Finalizing": "restart, reaper",
	"SettleFailure": "complete, reaper, evict", "Register": "register", "CheckSession": "claim",
	"Heartbeat": "heartbeat", "Claim": "claim", "Release": "release, drain-release", "Deregister": "deregister",
	"Drain": "drain", "Evict": "evict", "ExpireSessions": "reaper", "ExpireLeases": "reaper",
	"UnsettledLost": "reaper", "OrphanRunning": "reaper", "ListNodes": "read",
	"ListNodesPage": "not modelled: the paged view of the node rows the model reads whole (bounds_int_test.go)",
	"StatusNodes":   "not modelled: the bounded status view (bounds_int_test.go)",
	"PruneEvents":   "reaper (pruneEvents; events are not compared)", "CapEvents": "reaper (pruneEvents; events are not compared)",
	"Events":            "not modelled: the job event log is a view (snapshot_int_test.go)",
	"Stats":             "not modelled: /metrics (snapshot_int_test.go)",
	"RebuildJob":        "not modelled: rebuild from the bucket (rebuild_int_test.go)",
	"MarkStopRequested": "not modelled: declared on Store, implemented in pgstore, called nowhere in internal/control",
}

// declared collects the string constants of one named type in a package directory.
func declared(t testing.TB, dir, typ string) []string {
	t.Helper()
	var out []string
	for _, f := range parseDir(t, dir) {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, sp := range g.Specs {
				vs := sp.(*ast.ValueSpec)
				if id, ok := vs.Type.(*ast.Ident); ok && id.Name == typ {
					// X Typ = "literal": every value must be a string literal, or the scan
					// cannot read it.
					for i, v := range vs.Values {
						lit, ok := stringLit(v)
						if !ok {
							t.Fatalf("%s: const %s %s is not a string literal; the drift scan cannot read it (write it as %s = \"...\")",
								dir, vs.Names[i].Name, typ, typ)
						}
						out = append(out, lit)
					}
					continue
				}
				// X = Typ("literal"): a conversion is read too; any other conversion to Typ
				// (of a non-literal) fails the scan.
				for i, v := range vs.Values {
					c, ok := v.(*ast.CallExpr)
					if !ok {
						continue
					}
					if fn, ok := c.Fun.(*ast.Ident); !ok || fn.Name != typ || len(c.Args) != 1 {
						continue
					}
					lit, ok := stringLit(c.Args[0])
					if !ok {
						t.Fatalf("%s: const %s = %s(...) is not a string literal; the drift scan cannot read it", dir, vs.Names[i].Name, typ)
					}
					out = append(out, lit)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

func stringLit(e ast.Expr) (string, bool) {
	bl, ok := e.(*ast.BasicLit)
	if !ok || bl.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(bl.Value)
	return s, err == nil
}

func parseDir(t testing.TB, dir string) []*ast.File {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	fset := token.NewFileSet()
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		files = append(files, f)
	}
	return files
}

// crashPoints collects the string literal of every x.crash("...") call. A crash call
// whose argument is not a string literal (a named constant, a variable) fails the scan:
// it could not be read, so it would be a crash point the model never draws (review
// minor 4 of the strengthening build).
func crashPoints(t testing.TB, dir string) []string {
	t.Helper()
	var out []string
	for _, f := range parseDir(t, dir) {
		ast.Inspect(f, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "crash" {
				if len(c.Args) != 1 {
					t.Fatalf("%s: a crash call with %d arguments; the drift scan reads x.crash(\"point\")", dir, len(c.Args))
				}
				s, ok := stringLit(c.Args[0])
				if !ok {
					t.Fatalf("%s: a crash point that is not a string literal (%T); the drift scan cannot read it, write it as x.crash(\"point\")",
						dir, c.Args[0])
				}
				out = append(out, s)
			}
			return true
		})
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// interfaceMethods lists the methods of interface typ in dir.
func interfaceMethods(t *testing.T, dir, typ string) []string {
	t.Helper()
	var out []string
	for _, f := range parseDir(t, dir) {
		ast.Inspect(f, func(n ast.Node) bool {
			ts, ok := n.(*ast.TypeSpec)
			if !ok || ts.Name.Name != typ {
				return true
			}
			if it, ok := ts.Type.(*ast.InterfaceType); ok {
				for _, m := range it.Methods.List {
					for _, nm := range m.Names {
						out = append(out, nm.Name)
					}
				}
			}
			return false
		})
	}
	sort.Strings(out)
	return out
}

// codeSpace is the implementation's state space, read from the source.
type codeSpace struct {
	jobStates, attStates, nodeStates, crashPoints, ops, storeMethods []string
}

func readCodeSpace(t *testing.T) codeSpace {
	t.Helper()
	return codeSpace{
		jobStates:    declared(t, "../domain", "JobState"),
		attStates:    declared(t, "../domain", "AttemptState"),
		nodeStates:   declared(t, ".", "NodeState"),
		crashPoints:  crashPoints(t, "."),
		ops:          declared(t, "../objstore", "Op"),
		storeMethods: interfaceMethods(t, ".", "Store"),
	}
}

// modelSpace is what the model declares it covers.
func modelSpace() codeSpace {
	keys := func(m map[string]string) []string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	var ms codeSpace
	js := map[string]string{string(domain.JobAdmitting): "disrupted submit (filtered from read)"}
	for from, tos := range jobNext {
		js[string(from)] = ""
		for _, to := range tos {
			js[string(to)] = ""
		}
	}
	ms.jobStates = keys(js)
	as := map[string]string{}
	for from, tos := range attNext {
		as[string(from)] = ""
		for _, to := range tos {
			as[string(to)] = ""
		}
	}
	ms.attStates = keys(as)
	for _, n := range modelNodeStates {
		ms.nodeStates = append(ms.nodeStates, string(n))
	}
	sort.Strings(ms.nodeStates)
	ms.crashPoints = slices.Sorted(slices.Values(controlCrashPoints))
	ops := map[string]string{}
	for _, o := range disruptOps {
		ops[string(o)] = ""
	}
	for o := range notModelledOps {
		ops[string(o)] = ""
	}
	ms.ops = keys(ops)
	ms.storeMethods = keys(storeMethods)
	return ms
}

// modelNodeStates are the node states the model's mNode takes.
var modelNodeStates = []control.NodeState{control.NodeActive, control.NodeDraining, control.NodeLost, control.NodeLeft}

// drift lists the differences between the code's space and the model's.
func drift(code, model codeSpace) []string {
	var out []string
	cmp := func(what string, c, m []string) {
		for _, x := range c {
			if !slices.Contains(m, x) {
				out = append(out, what+" "+strconv.Quote(x)+" is in the code but not in the model")
			}
		}
		for _, x := range m {
			if !slices.Contains(c, x) {
				out = append(out, what+" "+strconv.Quote(x)+" is in the model but no longer in the code")
			}
		}
	}
	cmp("job state", code.jobStates, model.jobStates)
	cmp("attempt state", code.attStates, model.attStates)
	cmp("node state", code.nodeStates, model.nodeStates)
	cmp("crash point", code.crashPoints, model.crashPoints)
	cmp("objstore op", code.ops, model.ops)
	cmp("Store method", code.storeMethods, model.storeMethods)
	return out
}

func TestModelDriftGuard(t *testing.T) {
	code := readCodeSpace(t)
	if len(code.jobStates) == 0 || len(code.attStates) == 0 || len(code.nodeStates) == 0 || len(code.crashPoints) == 0 ||
		len(code.ops) == 0 || len(code.storeMethods) == 0 {
		t.Fatalf("the source scan found nothing for some kind (%+v): the scanner is broken, not the model", code)
	}
	for _, d := range drift(code, modelSpace()) {
		t.Errorf("model drift: %s. Change the model in model_int_test.go / model_disrupt_int_test.go against PLAN.md sections 2.2-2.4 (not against the code), in the same commit.", d)
	}
	for m, why := range storeMethods {
		if why == "" {
			t.Errorf("Store method %s has no model action or reason", m)
		}
	}
	for o, why := range notModelledOps {
		if slices.Contains(disruptOps, o) || why == "" {
			t.Errorf("objstore op %s is both drawn and listed as not modelled, or has no reason", o)
		}
	}
}

// TestModelDriftGuardCatchesDrift is the negative leg: a state, crash point, operation
// and Store method planted in the code's space are each reported, and so is one removed.
func TestModelDriftGuardCatchesDrift(t *testing.T) {
	code := readCodeSpace(t)
	if d := drift(code, modelSpace()); len(d) != 0 {
		t.Skipf("the guard itself fails (%v); TestModelDriftGuard reports it", d)
	}
	plant := func(name string, f func(*codeSpace)) {
		c := readCodeSpace(t)
		f(&c)
		if len(drift(c, modelSpace())) == 0 {
			t.Errorf("planted %s: the guard saw no drift", name)
		}
	}
	plant("job state", func(c *codeSpace) { c.jobStates = append(c.jobStates, "PAUSED") })
	plant("attempt state", func(c *codeSpace) { c.attStates = append(c.attStates, "PREEMPTED") })
	plant("node state", func(c *codeSpace) { c.nodeStates = append(c.nodeStates, "QUARANTINED") })
	plant("crash point", func(c *codeSpace) { c.crashPoints = append(c.crashPoints, "claim.after_grant") })
	plant("objstore op", func(c *codeSpace) { c.ops = append(c.ops, "Copy") })
	plant("Store method", func(c *codeSpace) { c.storeMethods = append(c.storeMethods, "Preempt") })
	plant("removed crash point", func(c *codeSpace) { c.crashPoints = c.crashPoints[1:] })
	// And the scanner reads the real source: a known constant of each kind is found.
	for _, want := range []struct {
		have []string
		x    string
	}{{code.jobStates, string(domain.JobFinalizing)}, {code.attStates, string(domain.AttemptLost)},
		{code.nodeStates, string(control.NodeDraining)}, {code.crashPoints, "loss.before_charge"},
		{code.ops, string(objstore.OpGetStream)}, {code.storeMethods, "DecideIntent"}} {
		if !slices.Contains(want.have, want.x) {
			t.Errorf("the scanner missed %q (found %v)", want.x, want.have)
		}
	}
}

// fatalRec is a testing.TB whose Fatalf panics with its message, so a test can show the
// scanner refuses a source it cannot read.
type fatalRec struct{ testing.TB }

type fatalMsg string

func (fatalRec) Fatalf(format string, a ...any) { panic(fatalMsg(fmt.Sprintf(format, a...))) }
func (fatalRec) Fatal(a ...any)                 { panic(fatalMsg(fmt.Sprint(a...))) }
func (fatalRec) Helper()                        {}

func scanFails(t *testing.T, f func(testing.TB)) (msg string) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			m, ok := r.(fatalMsg)
			if !ok {
				panic(r)
			}
			msg = string(m)
		}
	}()
	f(fatalRec{t})
	return ""
}

// TestDriftScannerRefusesWhatItCannotRead is the scanner's negative leg (review minor 4):
// a crash point passed as a named constant, and a state constant whose value is not a
// string literal, fail the scan instead of going unseen; the conversion form
// X = JobState("...") is read.
func TestDriftScannerRefusesWhatItCannotRead(t *testing.T) {
	write := func(src string) string {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	named := write("package x\n\ntype s struct{ crash func(string) }\n\nconst p = \"claim.after_grant\"\n\nfunc (x s) f() { x.crash(p) }\n")
	if msg := scanFails(t, func(tb testing.TB) { crashPoints(tb, named) }); !strings.Contains(msg, "not a string literal") {
		t.Errorf("a crash point passed as a named constant: scan said %q, want a refusal", msg)
	}
	lit := write("package x\n\ntype s struct{ crash func(string) }\n\nfunc (x s) f() { x.crash(\"claim.after_grant\") }\n")
	if got := crashPoints(t, lit); !slices.Equal(got, []string{"claim.after_grant"}) {
		t.Errorf("a literal crash point: scan found %v", got)
	}
	typed := write("package x\n\ntype JobState string\n\nconst base = \"PAUSED\"\n\nconst JobPaused JobState = base\n")
	if msg := scanFails(t, func(tb testing.TB) { declared(tb, typed, "JobState") }); !strings.Contains(msg, "not a string literal") {
		t.Errorf("a typed state constant of a named value: scan said %q, want a refusal", msg)
	}
	conv := write("package x\n\ntype JobState string\n\nconst (\n\tJobPaused = JobState(\"PAUSED\")\n\tJobHeld JobState = \"HELD\"\n)\n")
	if got := declared(t, conv, "JobState"); !slices.Equal(got, []string{"HELD", "PAUSED"}) {
		t.Errorf("a converted and a typed state constant: scan found %v", got)
	}
	convNamed := write("package x\n\ntype JobState string\n\nconst base = \"PAUSED\"\n\nconst JobPaused = JobState(base)\n")
	if msg := scanFails(t, func(tb testing.TB) { declared(tb, convNamed, "JobState") }); !strings.Contains(msg, "not a string literal") {
		t.Errorf("a state converted from a named value: scan said %q, want a refusal", msg)
	}
}
