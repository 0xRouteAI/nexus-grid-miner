package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The miner consumes the contract published in NEXUS-GRID/api/. These tests
// make that consumption explicit and fixed:
//
//   - testdata/contract/lock.json pins the contract version, the wire
//     endpoint, the supported wire versions and the SHA-256 of every published
//     copy it reads plus every mirrored wire fixture;
//   - testdata/contract/frames.json records, per frame, which v1 fields the
//     agent consumes, which it deliberately ignores, and the additive v2
//     properties;
//   - testdata/contract/published/ holds byte-identical copies of the v1/v2
//     manifests and the v1 -> v2 compatibility report;
//   - testdata/contract/matrix/ holds the published positive frames so both
//     wire versions always execute.
//
// A contract bump is therefore a deliberate edit of lock.json and frames.json
// with the copied artifacts, reviewed together with the agent change.
const contractDir = "testdata/contract"

type contractLock struct {
	Contract          string            `json:"contract"`
	Version           string            `json:"version"`
	Endpoint          string            `json:"endpoint"`
	WireVersions      []int             `json:"wire_versions"`
	LatestWireVersion int               `json:"latest_wire_version"`
	Source            contractSource    `json:"source"`
	Published         map[string]string `json:"published"`
	MirroredWire      map[string]string `json:"mirrored_wire"`
	UpstreamArtifacts map[string]string `json:"upstream_artifacts"`
}

type contractSource struct {
	Repository  string `json:"repository"`
	Path        string `json:"path"`
	VersionFile string `json:"version_file"`
	Commit      string `json:"commit"`
}

type frameMatrix struct {
	ContractVersion string                 `json:"contract_version"`
	Source          string                 `json:"source"`
	Frames          map[string]frameFields `json:"frames"`
}

type frameFields struct {
	Direction       string   `json:"direction"`
	GoType          string   `json:"go_type"`
	ConsumedV1      []string `json:"consumed_v1"`
	IgnoredV1       []string `json:"ignored_v1"`
	ConsumedV2Added []string `json:"consumed_v2_added"`
	IgnoredV2Added  []string `json:"ignored_v2_added"`
	ConsumedV3Added []string `json:"consumed_v3_added"`
	IgnoredV3Added  []string `json:"ignored_v3_added"`
}

func (f frameFields) v2Added() []string {
	added := append([]string(nil), f.ConsumedV2Added...)
	return append(added, f.IgnoredV2Added...)
}

func (f frameFields) v3Added() []string {
	added := append([]string(nil), f.ConsumedV3Added...)
	return append(added, f.IgnoredV3Added...)
}

type wireManifest struct {
	Contract        string              `json:"contract"`
	Version         int                 `json:"version"`
	Status          string              `json:"status"`
	Endpoint        string              `json:"endpoint"`
	Encoding        string              `json:"encoding"`
	Schema          string              `json:"schema"`
	SupersetOf      int                 `json:"superset_of"`
	Adds            map[string][]string `json:"adds"`
	ReservedNotSent []string            `json:"reserved_not_sent"`
	Frames          struct {
		MinerToServer []string `json:"miner_to_server"`
		ServerToMiner []string `json:"server_to_miner"`
	} `json:"frames"`
}

type compatReport struct {
	Contract    string                          `json:"contract"`
	From        int                             `json:"from"`
	To          int                             `json:"to"`
	Compatible  bool                            `json:"compatible"`
	Frames      map[string]compatReportFrameRef `json:"frames"`
	AddedFrames []string                        `json:"added_frames"`
}

type compatReportFrameRef struct {
	AddedProperties   []string `json:"added_properties"`
	RemovedProperties []string `json:"removed_properties"`
	RequiredAdded     []string `json:"required_added"`
	RequiredRemoved   []string `json:"required_removed"`
	TypeChanges       []string `json:"type_changes"`
}

// frameGoTypes is the closed set of frames the agent implements. Frames that
// the server sends share ServerMessage, which is a permissive union.
var frameGoTypes = map[string]reflect.Type{
	"Register":      reflect.TypeOf(Register{}),
	"Heartbeat":     reflect.TypeOf(Heartbeat{}),
	"ClientResult":  reflect.TypeOf(ClientResult{}),
	"ServerMessage": reflect.TypeOf(ServerMessage{}),
	"ResultAck":     reflect.TypeOf(ResultAck{}),
}

func loadContractLock(t *testing.T) contractLock {
	t.Helper()
	var lock contractLock
	readContractJSON(t, filepath.Join(contractDir, "lock.json"), &lock)
	return lock
}

func loadFrameMatrix(t *testing.T) frameMatrix {
	t.Helper()
	var matrix frameMatrix
	readContractJSON(t, filepath.Join(contractDir, "frames.json"), &matrix)
	return matrix
}

func readContractJSON(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
}

func TestContractLockMatchesPackage(t *testing.T) {
	lock := loadContractLock(t)

	if lock.Contract != "nexus-grid" {
		t.Errorf("lock contract = %q, want nexus-grid", lock.Contract)
	}
	if lock.Version != ContractVersion {
		t.Errorf("lock version = %q, ContractVersion = %q; bump both deliberately", lock.Version, ContractVersion)
	}
	if lock.Endpoint != WireEndpoint {
		t.Errorf("lock endpoint = %q, WireEndpoint = %q", lock.Endpoint, WireEndpoint)
	}
	if lock.LatestWireVersion != ProtocolVersion {
		t.Errorf("lock latest wire version = %d, ProtocolVersion = %d", lock.LatestWireVersion, ProtocolVersion)
	}
	if want := []int{WireVersionV1, WireVersionV2, WireVersionV3}; !reflect.DeepEqual(lock.WireVersions, want) {
		t.Errorf("lock wire_versions = %v, want %v", lock.WireVersions, want)
	}
	for _, v := range lock.WireVersions {
		if !SupportsWireVersion(v) {
			t.Errorf("SupportsWireVersion(%d) = false for a pinned version", v)
		}
	}
	for _, v := range []int{0, WireVersionV3 + 1, -1} {
		if SupportsWireVersion(v) {
			t.Errorf("SupportsWireVersion(%d) = true for an unpinned version", v)
		}
	}

	source := lock.Source
	if source.Repository != "0xRouteAI/NEXUS-GRID" || source.Path != "api/" ||
		source.VersionFile != "api/VERSION" || source.Commit == "" {
		t.Errorf("lock source is incomplete: %+v", source)
	}

	if len(lock.Published) == 0 || len(lock.MirroredWire) == 0 || len(lock.UpstreamArtifacts) == 0 {
		t.Fatalf("lock has an empty artifact set: %+v", lock)
	}
}

// TestPinnedDigestsMatch proves the copied contract artifacts and mirrored wire
// fixtures still byte-match the lock. Unlike the shell gate this runs from a
// plain `go test ./internal/protocol/`.
func TestPinnedDigestsMatch(t *testing.T) {
	lock := loadContractLock(t)

	checkPinnedSet(t, filepath.Join(contractDir, "published"), lock.Published)
	checkPinnedSet(t, filepath.Join("testdata", "wire"), lock.MirroredWire)

	wantUpstream := []string{
		"openapi/nexus-grid.v1.yaml",
		"ws/v1/frames.schema.json",
		"ws/v2/frames.schema.json",
		"ws/v3/frames.schema.json",
	}
	if len(lock.UpstreamArtifacts) != len(wantUpstream) {
		t.Errorf("upstream_artifacts has %d entries, want %d", len(lock.UpstreamArtifacts), len(wantUpstream))
	}
	for _, name := range wantUpstream {
		digest, ok := lock.UpstreamArtifacts[name]
		if !ok {
			t.Errorf("upstream_artifacts is missing %s", name)
			continue
		}
		if !isSHA256Hex(digest) {
			t.Errorf("upstream_artifacts[%s] is not a SHA-256 hex digest: %q", name, digest)
		}
	}
}

func checkPinnedSet(t *testing.T, dir string, pinned map[string]string) {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		seen[name] = true
		want, ok := pinned[name]
		if !ok {
			t.Errorf("%s is not pinned in lock.json; add it deliberately with its digest", filepath.Join(dir, name))
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Errorf("read %s: %v", filepath.Join(dir, name), err)
			continue
		}
		if got := sha256.Sum256(raw); hex.EncodeToString(got[:]) != want {
			t.Errorf("%s no longer matches lock.json; a contract change must update the lock deliberately", filepath.Join(dir, name))
		}
	}
	for name := range pinned {
		if !seen[name] {
			t.Errorf("lock.json pins %s but the file is missing from %s", name, dir)
		}
	}
}

func TestPublishedManifestsMatchFrameMatrix(t *testing.T) {
	matrix := loadFrameMatrix(t)

	var v1, v2, v3 wireManifest
	readContractJSON(t, filepath.Join(contractDir, "published", "ws_v1_manifest.json"), &v1)
	readContractJSON(t, filepath.Join(contractDir, "published", "ws_v2_manifest.json"), &v2)
	readContractJSON(t, filepath.Join(contractDir, "published", "ws_v3_manifest.json"), &v3)

	for version, manifest := range map[int]wireManifest{WireVersionV1: v1, WireVersionV2: v2, WireVersionV3: v3} {
		if manifest.Contract != "nexus-grid-ws" {
			t.Errorf("v%d manifest contract = %q", version, manifest.Contract)
		}
		if manifest.Version != version {
			t.Errorf("v%d manifest version = %d", version, manifest.Version)
		}
		if !SupportsWireVersion(manifest.Version) {
			t.Errorf("v%d manifest version is not supported by this agent", version)
		}
		if manifest.Endpoint != WireEndpoint {
			t.Errorf("v%d manifest endpoint = %q, WireEndpoint = %q", version, manifest.Endpoint, WireEndpoint)
		}
		if manifest.Encoding != "text" || manifest.Schema != "frames.schema.json" {
			t.Errorf("v%d manifest encoding/schema changed: %q/%q", version, manifest.Encoding, manifest.Schema)
		}
		if version == WireVersionV3 {
			if got, want := framesByDirection(matrix, "miner_to_server"), manifest.Frames.MinerToServer; !sameStrings(got, sortedCopy(want)) {
				t.Errorf("v%d miner_to_server frames = %v, frame matrix = %v", version, want, got)
			}
			if got, want := framesByDirection(matrix, "server_to_miner"), manifest.Frames.ServerToMiner; !sameStrings(got, sortedCopy(want)) {
				t.Errorf("v%d server_to_miner frames = %v, frame matrix = %v", version, want, got)
			}
		} else {
			// Older manifests must be subsets of what the agent implements:
			// a newer frame (result_ack) must not retroactively appear in them.
			for _, name := range manifest.Frames.MinerToServer {
				if _, ok := matrix.Frames[name]; !ok {
					t.Errorf("v%d miner_to_server frame %q missing from frame matrix", version, name)
				}
			}
			for _, name := range manifest.Frames.ServerToMiner {
				if _, ok := matrix.Frames[name]; !ok {
					t.Errorf("v%d server_to_miner frame %q missing from frame matrix", version, name)
				}
			}
			if containsString(manifest.Frames.ServerToMiner, "result_ack") {
				t.Errorf("v%d manifest lists result_ack before v3 added it", version)
			}
		}
	}

	if v1.Status != "frozen" {
		t.Errorf("v1 manifest status = %q, want frozen", v1.Status)
	}
	if v2.Status != "negotiated" || v2.SupersetOf != WireVersionV1 {
		t.Errorf("v2 manifest status/superset_of = %q/%d", v2.Status, v2.SupersetOf)
	}
	// The published v2 manifest's "adds" predates the additive artifact /
	// upload extensions the agent later recorded in its frame matrix, so it
	// must be a subset of the matrix's v2 additions, not necessarily equal.
	for name, added := range v2.Adds {
		fields, ok := matrix.Frames[name]
		if !ok {
			t.Errorf("v2 manifest adds fields to unknown frame %q", name)
			continue
		}
		for _, field := range added {
			if !containsString(fields.v2Added(), field) {
				t.Errorf("%s v2 manifest addition %q missing from frame matrix %v", name, field, fields.v2Added())
			}
		}
	}
	for _, reserved := range v2.ReservedNotSent {
		if _, ok := matrix.Frames[reserved]; ok {
			t.Errorf("reserved frame %q is not implemented but appears in the matrix", reserved)
		}
	}
	if v3.Status != "negotiated" || v3.SupersetOf != WireVersionV2 {
		t.Errorf("v3 manifest status/superset_of = %q/%d", v3.Status, v3.SupersetOf)
	}
	for name, added := range v3.Adds {
		if name == "frames" {
			// v3 adds a whole frame rather than fields on an existing one.
			if !sameStrings(sortedCopy(added), []string{"result_ack"}) {
				t.Errorf("v3 manifest adds frames = %v, want [result_ack]", added)
			}
			continue
		}
		if name == "registered" {
			// Same field name, higher enum value — not a new property.
			if !sameStrings(sortedCopy(added), []string{"protocol_version enum value 3"}) {
				t.Errorf("v3 registered additions = %v", added)
			}
			continue
		}
		fields, ok := matrix.Frames[name]
		if !ok {
			t.Errorf("v3 manifest adds fields to unknown frame %q", name)
			continue
		}
		if !sameStrings(sortedCopy(added), sortedCopy(fields.v3Added())) {
			t.Errorf("%s v3 additions = %v, frame matrix = %v", name, added, fields.v3Added())
		}
	}
}

func TestPublishedCompatReportMatchesFrameMatrix(t *testing.T) {
	matrix := loadFrameMatrix(t)

	var report compatReport
	readContractJSON(t, filepath.Join(contractDir, "published", "ws_compat_report.json"), &report)

	if report.Contract != "nexus-grid-ws" || report.From != WireVersionV1 ||
		report.To != WireVersionV2 || !report.Compatible {
		t.Errorf("compat report header changed: %+v", report)
	}
	// The v1 -> v2 report predates result_ack (added in v3), so it covers
	// every frame except that one.
	if len(report.Frames) != len(matrix.Frames)-1 {
		t.Errorf("compat report covers %d frames, matrix has %d (minus result_ack)",
			len(report.Frames), len(matrix.Frames))
	}

	for name, fields := range matrix.Frames {
		if name == "result_ack" {
			if _, ok := report.Frames[name]; ok {
				t.Errorf("v1 -> v2 compat report lists result_ack before v3 added it")
			}
			continue
		}
		entry, ok := report.Frames[name]
		if !ok {
			t.Errorf("compat report is missing frame %q", name)
			continue
		}
		if len(entry.RemovedProperties) != 0 || len(entry.RequiredAdded) != 0 ||
			len(entry.RequiredRemoved) != 0 || len(entry.TypeChanges) != 0 {
			t.Errorf("%s v1 -> v2 is not additive-only: %+v", name, entry)
		}
		if !sameStrings(sortedCopy(entry.AddedProperties), sortedCopy(fields.v2Added())) {
			t.Errorf("%s v2 additions = %v, frame matrix records %v",
				name, entry.AddedProperties, fields.v2Added())
		}
	}
}

// TestPublishedCompatReportV2V3MatchesFrameMatrix pins the v2 -> v3 report:
// receipt fields on result plus the new result_ack frame, additive only.
func TestPublishedCompatReportV2V3MatchesFrameMatrix(t *testing.T) {
	matrix := loadFrameMatrix(t)

	var report compatReport
	readContractJSON(t, filepath.Join(contractDir, "published", "ws_compat_report_v2_v3.json"), &report)

	if report.Contract != "nexus-grid-ws" || report.From != WireVersionV2 ||
		report.To != WireVersionV3 || !report.Compatible {
		t.Errorf("v2 -> v3 compat report header changed: %+v", report)
	}
	if !sameStrings(sortedCopy(report.AddedFrames), []string{"result_ack"}) {
		t.Errorf("v2 -> v3 compat report added_frames = %v, want [result_ack]", report.AddedFrames)
	}
	// Every pre-existing frame except the new result_ack must be covered.
	if len(report.Frames) != len(matrix.Frames)-1 {
		t.Errorf("v2 -> v3 compat report covers %d frames, matrix has %d (minus result_ack)",
			len(report.Frames), len(matrix.Frames))
	}

	for name, fields := range matrix.Frames {
		if name == "result_ack" {
			if _, ok := report.Frames[name]; ok {
				t.Errorf("v2 -> v3 compat report should list result_ack under added_frames, not per-frame additions")
			}
			continue
		}
		entry, ok := report.Frames[name]
		if !ok {
			t.Errorf("v2 -> v3 compat report is missing frame %q", name)
			continue
		}
		if len(entry.RemovedProperties) != 0 || len(entry.RequiredAdded) != 0 ||
			len(entry.RequiredRemoved) != 0 || len(entry.TypeChanges) != 0 {
			t.Errorf("%s v2 -> v3 is not additive-only: %+v", name, entry)
		}
		if !sameStrings(sortedCopy(entry.AddedProperties), sortedCopy(fields.v3Added())) {
			t.Errorf("%s v3 additions = %v, frame matrix records %v",
				name, entry.AddedProperties, fields.v3Added())
		}
	}
}

func TestFrameFieldCoverageMatchesTypes(t *testing.T) {
	matrix := loadFrameMatrix(t)

	if matrix.ContractVersion != ContractVersion {
		t.Errorf("frame matrix contract version = %q, ContractVersion = %q", matrix.ContractVersion, ContractVersion)
	}
	for name, fields := range matrix.Frames {
		typ, ok := frameGoTypes[fields.GoType]
		if !ok {
			t.Errorf("%s has unknown go_type %q", name, fields.GoType)
			continue
		}
		if fields.Direction != "miner_to_server" && fields.Direction != "server_to_miner" {
			t.Errorf("%s has unknown direction %q", name, fields.Direction)
		}

		tags := jsonTags(typ)
		consumed := append(append(append([]string(nil), fields.ConsumedV1...), fields.ConsumedV2Added...), fields.ConsumedV3Added...)
		for _, field := range consumed {
			if !tags[field] {
				t.Errorf("%s consumed field %q has no json tag on %s", name, field, fields.GoType)
			}
		}
		// result_ack arrived in v3, so it has no v1 fields; every older frame
		// must record the mandatory v1 discriminator.
		if name != "result_ack" && !containsString(fields.ConsumedV1, "type") {
			t.Errorf("%s does not record the mandatory v1 field \"type\"", name)
		}
		for _, field := range fields.IgnoredV1 {
			if containsString(fields.ConsumedV1, field) {
				t.Errorf("%s records v1 field %q as both consumed and ignored", name, field)
			}
		}
		for _, field := range fields.IgnoredV2Added {
			if containsString(fields.ConsumedV2Added, field) {
				t.Errorf("%s records v2 field %q as both consumed and ignored", name, field)
			}
		}
		for _, field := range fields.IgnoredV3Added {
			if containsString(fields.ConsumedV3Added, field) {
				t.Errorf("%s records v3 field %q as both consumed and ignored", name, field)
			}
		}
	}
}

// TestFixedWireVersionMatrix executes the published positive frames for
// every wire version. Version 1 frames must parse with the v2/v3-only fields
// absent; version 2 frames must negotiate version 2; version 3 frames must
// negotiate version 3.
func TestFixedWireVersionMatrix(t *testing.T) {
	matrix := loadFrameMatrix(t)

	for _, version := range []int{WireVersionV1, WireVersionV2, WireVersionV3} {
		dir := filepath.Join(contractDir, "matrix", fmt.Sprintf("v%d", version))
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read %s: %v", dir, err)
		}
		if len(entries) == 0 {
			t.Fatalf("wire version %d has no matrix frames", version)
		}

		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}

			var envelope struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(raw, &envelope); err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			fields, ok := matrix.Frames[envelope.Type]
			if !ok {
				t.Errorf("%s has unknown frame type %q", path, envelope.Type)
				continue
			}
			typ, ok := frameGoTypes[fields.GoType]
			if !ok {
				t.Errorf("%s maps to unknown go_type %q", path, fields.GoType)
				continue
			}

			target := reflect.New(typ).Interface()
			if err := json.Unmarshal(raw, target); err != nil {
				t.Errorf("v%d frame %s does not parse into %s: %v", version, entry.Name(), fields.GoType, err)
				continue
			}
			assertNegotiatedVersion(t, version, envelope.Type, target)
			assertNoNewerFields(t, version, path, raw, fields)
		}
	}
}

func assertNegotiatedVersion(t *testing.T, version int, frame string, target any) {
	t.Helper()
	switch version {
	case WireVersionV1:
		if msg, ok := target.(*ServerMessage); ok && frame == "registered" && msg.ProtocolVersion != 0 {
			t.Errorf("v1 registered frame carries protocol_version %d", msg.ProtocolVersion)
		}
	case WireVersionV2:
		switch frame {
		case "register":
			if reg, ok := target.(*Register); ok && reg.ProtocolVersion != WireVersionV2 {
				t.Errorf("v2 register frame has protocol_version %d", reg.ProtocolVersion)
			}
		case "registered":
			if msg, ok := target.(*ServerMessage); ok && msg.ProtocolVersion != WireVersionV2 {
				t.Errorf("v2 registered frame has protocol_version %d", msg.ProtocolVersion)
			}
		}
	case WireVersionV3:
		switch frame {
		case "register":
			if reg, ok := target.(*Register); ok && reg.ProtocolVersion != WireVersionV3 {
				t.Errorf("v3 register frame has protocol_version %d", reg.ProtocolVersion)
			}
		case "registered":
			if msg, ok := target.(*ServerMessage); ok && msg.ProtocolVersion != WireVersionV3 {
				t.Errorf("v3 registered frame has protocol_version %d", msg.ProtocolVersion)
			}
		}
	}
}

func assertNoNewerFields(t *testing.T, version int, path string, raw []byte, fields frameFields) {
	t.Helper()
	if version == WireVersionV3 {
		return // newest tier: every field is allowed
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatalf("parse %s keys: %v", path, err)
	}
	newer := append(append(append([]string(nil), fields.ConsumedV3Added...), fields.IgnoredV3Added...), fields.v3Added()...)
	if version == WireVersionV1 {
		newer = append(newer, fields.v2Added()...)
	}
	for _, field := range newer {
		if _, ok := keys[field]; ok {
			t.Errorf("v%d matrix frame %s carries newer-only field %q", version, path, field)
		}
	}
}

func TestAgentFramesCarryConsumedFields(t *testing.T) {
	matrix := loadFrameMatrix(t)

	registerKeys := marshalKeys(t, wireRegister())
	for _, field := range matrix.Frames["register"].v2Added() {
		if containsString(matrix.Frames["register"].IgnoredV2Added, field) {
			if _, ok := registerKeys[field]; ok {
				t.Errorf("register sends optional v2 field %q the agent does not use", field)
			}
			continue
		}
		if _, ok := registerKeys[field]; !ok {
			t.Errorf("register lost consumed v2 field %q", field)
		}
	}
	for _, field := range matrix.Frames["register"].ConsumedV1 {
		if _, ok := registerKeys[field]; !ok {
			t.Errorf("register lost v1 field %q", field)
		}
	}

	heartbeatKeys := marshalKeys(t, Heartbeat{Type: "heartbeat", Inflight: 1, TS: 1768500000})
	for _, field := range matrix.Frames["heartbeat"].ConsumedV1 {
		if _, ok := heartbeatKeys[field]; !ok {
			t.Errorf("heartbeat lost v1 field %q", field)
		}
	}

	successKeys := marshalKeys(t, Success("task-1", 12, map[string]any{"results": []float64{0.1}}))
	for _, field := range []string{"type", "task_id", "ok", "latency_ms", "result"} {
		if _, ok := successKeys[field]; !ok {
			t.Errorf("success result lost v1 field %q", field)
		}
	}
	if _, ok := successKeys["error"]; ok {
		t.Error("success result carries an error field")
	}
	if _, ok := successKeys["usage"]; ok {
		t.Error("result sends optional v2 usage the agent does not use")
	}

	failureKeys := marshalKeys(t, Failure("task-1", 12, "tei down"))
	for _, field := range []string{"type", "task_id", "ok", "latency_ms", "error"} {
		if _, ok := failureKeys[field]; !ok {
			t.Errorf("failure result lost v1 field %q", field)
		}
	}
	if _, ok := failureKeys["result"]; ok {
		t.Error("failure result carries a result payload")
	}
}

// TestSignatureSampleMatchesRegisterFrame cross-checks the pinned EIP-191
// sample with the golden register frame. The signing package rebuilds the
// message itself; this test makes sure the two fixtures cannot drift apart.
func TestSignatureSampleMatchesRegisterFrame(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "wire", "eip191.txt"))
	if err != nil {
		t.Fatalf("read eip191.txt: %v", err)
	}
	var register Register
	readContractJSON(t, filepath.Join("testdata", "wire", "register.json"), &register)

	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != 6 || lines[0] != "NEXUS GRID miner registration" {
		t.Fatalf("unexpected signature sample: %q", string(raw))
	}
	values := map[string]string{}
	for _, line := range lines[1:] {
		key, value, ok := strings.Cut(line, ": ")
		if !ok {
			t.Fatalf("malformed signature line %q", line)
		}
		values[key] = value
	}

	checks := map[string]string{
		"Wallet":    register.Wallet,
		"Node ID":   register.NodeID,
		"Challenge": register.Challenge,
		"Issued At": register.IssuedAt,
	}
	for key, want := range checks {
		if values[key] != want {
			t.Errorf("signature sample %s = %q, register frame = %q", key, values[key], want)
		}
	}
	if values["Domain"] == "" {
		t.Error("signature sample has an empty domain")
	}
	if len(register.Signature) != 132 || !strings.HasPrefix(register.Signature, "0x") {
		t.Errorf("register signature is not a 65-byte hex string: %q", register.Signature)
	}
}

// TestProtocolImportsStandardLibraryOnly proves the package builds with the
// standard library alone: the miner never needs the private control plane or
// a third-party frame library to consume the published contract.
func TestProtocolImportsStandardLibraryOnly(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(info os.FileInfo) bool {
		return !strings.HasSuffix(info.Name(), "_test.go")
	}, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse package: %v", err)
	}
	if len(pkgs) == 0 {
		t.Fatal("no package files found")
	}

	for _, pkg := range pkgs {
		for name, file := range pkg.Files {
			for _, spec := range file.Imports {
				path, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					t.Errorf("%s has an unreadable import: %v", name, err)
					continue
				}
				first := strings.SplitN(path, "/", 2)[0]
				if strings.Contains(first, ".") {
					t.Errorf("%s imports non-standard package %q", name, path)
				}
			}
		}
	}
}

func framesByDirection(matrix frameMatrix, direction string) []string {
	var names []string
	for name, fields := range matrix.Frames {
		if fields.Direction == direction {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func marshalKeys(t *testing.T, value any) map[string]json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal %T: %v", value, err)
	}
	keys := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatalf("unmarshal %T: %v", value, err)
	}
	return keys
}

func jsonTags(typ reflect.Type) map[string]bool {
	tags := map[string]bool{}
	for i := 0; i < typ.NumField(); i++ {
		name := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if name != "" && name != "-" {
			tags[name] = true
		}
	}
	return tags
}

func sortedCopy(values []string) []string {
	out := append([]string(nil), values...)
	sort.Strings(out)
	return out
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func isSHA256Hex(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
