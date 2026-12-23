// Package agentprop holds the stateful property of the node agent against the real
// control plane (agent_int_test.go): the real agent.Node, the real httpapi server and
// client, the real control.Service on real Postgres, the scripted runner and one manual
// clock for both sides. The package has no product code; it exists so that test may
// import the adapters (httpapi, pgstore, objstore) that internal/agent itself must not
// (agent_work/scripts/check-imports.sh).
package agentprop
