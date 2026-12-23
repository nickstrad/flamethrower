// Story: the scripted runner keeps the runner contract.
//
// What these tests prove: the test-only scripted runner (vmmtest), driven through the
// real attempt executor, classifies every contract case the way the Firecracker runner
// must (success, empty output, non-zero exit, run timeout, stop, guest crash, output too
// large, children left running, log cap), so control-plane tests may use it.
// How they probe: the shared contract cases, with ScriptFor translating each guest
// command into a scripted behaviour.
// What they do not prove: anything about a real guest; firecracker_test.go runs the same
// cases on real microVMs.
package runnertest

import (
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/agent"
	"github.com/nickstrad/flamethrower/internal/vmm/vmmtest"
)

func TestScriptedRunnerContract(t *testing.T) {
	r := &vmmtest.Runner{Script: ScriptFor()}
	Run(t, r, agent.Image{Kernel: "unused", Rootfs: "unused", BootArgs: "console=ttyS0"}, 100*time.Millisecond)
}
