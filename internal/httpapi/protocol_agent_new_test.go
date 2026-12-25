// Story: helpers for the protocol tests that use D38's fields (kept apart from
// protocol_agent_test.go so that file also compiles against the code before D38, where it
// was run as the witness).
//
// What these tests prove: nothing on their own; setProtocol and checkMismatch are used by
// TestAgentStopsOnProtocolMismatch.
// How they probe: n/a.
// What they do not prove: n/a.
package httpapi_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/nickstrad/flamethrower/internal/agent"
)

func setProtocol(cfg *agent.Config, p int, v string) { cfg.Protocol, cfg.AgentVersion = p, v }

func checkMismatch(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, agent.ErrProtocolMismatch) {
		t.Fatalf("Run's error %v does not wrap agent.ErrProtocolMismatch (the agent's exit 3)", err)
	}
	if !strings.Contains(err.Error(), "this agent speaks protocol 2") {
		t.Fatalf("Run's error %v does not name the agent's own protocol", err)
	}
}
