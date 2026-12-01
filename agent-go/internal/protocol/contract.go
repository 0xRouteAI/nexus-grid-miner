package protocol

// The miner consumes the fixed contract published by the control plane under
// NEXUS-GRID/api/. These constants are the miner-side half of that lock: they
// are checked against testdata/contract/lock.json and the published manifests
// by contract_test.go, so a contract bump is a deliberate, reviewable change.
//
// The wire fixtures in testdata/wire stay byte-identical to the control
// plane's internal/contract/testdata/wire; the platform CI job diffs them.
const (
	// ContractVersion is the published HTTP/WS contract version
	// (NEXUS-GRID/api/VERSION) this agent was built against.
	ContractVersion = "1.0.0"

	// WireEndpoint is the fixed WebSocket path the agent dials.
	WireEndpoint = "/ws/miner"

	// WireVersionV1 is the frozen first wire version. It remains accepted so
	// an older server can negotiate down without a new agent build.
	WireVersionV1 = 1

	// WireVersionV2 is the negotiated wire version: a strict superset of v1
	// that adds only optional properties (`protocol_version`, `features` on
	// register/registered and `usage` on result).
	WireVersionV2 = 2

	// WireVersionV3 is the negotiated wire version for signed receipts and
	// result_ack (ADR-0014). It is a strict superset of v2.
	WireVersionV3 = 3
)

// SupportsWireVersion reports whether this agent can run against a server that
// negotiated version v. Version 0 means the server did not answer with a
// version at all and is not a supported negotiation result.
func SupportsWireVersion(v int) bool {
	return v == WireVersionV1 || v == WireVersionV2 || v == WireVersionV3
}
