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
// the comparison fails on a planted state, crash point, operation and Store method.
// How they probe: go/parser over the package sources; no database.
// What they do not prove: that the model's transitions for a state are right (the
// model property and review against PLAN.md sections 2.2-2.4 do that), or anything
// about internal/agent (its own property guards it).
package control_test

import (
	"go/ast"
	"go/parser"
	"go/token"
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
	"PruneEvents": "reaper (pruneEvents; events are not compared)", "CapEvents": "reaper (pruneEvents; events are not compared)",
	"Events":            "not modelled: the job event log is a view (snapshot_int_test.go)",
	"Stats":             "not modelled: /metrics (snapshot_int_test.go)",
	"RebuildJob":        "not modelled: rebuild from the bucket (rebuild_int_test.go)",
	"MarkStopRequested": "not modelled: declared on Store, implemented in pgstore, called nowhere in internal/control",
}

// declared collects the string constants of one named type in a package directory.
func declared(t *testing.T, dir, typ string) []string {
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
				id, ok := vs.Type.(*ast.Ident)
				if !ok || id.Name != typ {
					continue
				}
				for _, v := range vs.Values {
					if bl, ok := v.(*ast.BasicLit); ok && bl.Kind == token.STRING {
						s, _ := strconv.Unquote(bl.Value)
						out = append(out, s)
					}
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

func parseDir(t *testing.T, dir string) []*ast.File {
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

// crashPoints collects the string literal of every x.crash("...") call.
func crashPoints(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	for _, f := range parseDir(t, dir) {
		ast.Inspect(f, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok || len(c.Args) != 1 {
				return true
			}
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "crash" {
				if bl, ok := c.Args[0].(*ast.BasicLit); ok && bl.Kind == token.STRING {
					s, _ := strconv.Unquote(bl.Value)
					out = append(out, s)
				}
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
