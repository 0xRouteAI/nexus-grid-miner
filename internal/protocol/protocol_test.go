package protocol

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The fixtures are generated from these constructors and the same directory is
// shipped byte-identically in the control-plane repository, which parses the
// register and result frames with its own contract types.
func readWireFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "wire", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return raw
}

func wireRegister() Register {
	return Register{
		Type:            "register",
		ProtocolVersion: ProtocolVersion,
		Wallet:          "0x1111111111111111111111111111111111111111",
		GPUModel:        "NVIDIA Test",
		VRAMMB:          8192,
		Models:          []string{ModelEmbedding},
		ModelVersions: []ModelAdvert{{
			Slug:       ModelEmbedding,
			Version:    "1.0.0",
			Capability: CapEmbedding,
			Backend:    "tei-embed",
			ModelRef:   "BAAI/bge-m3",
		}},
		AgentVersion: "0.1.0",
		NodeID:       "node-1",
		// Placeholder only: the field name is the contract, the value is not.
		Signature: "0x" + strings.Repeat("00", 65),
		IssuedAt:  time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC).Format(time.RFC3339),
		Challenge: "abc123challenge",
	}
}

func TestMarshalsMatchWireFixtures(t *testing.T) {
	cases := []struct {
		fixture string
		value   any
	}{
		{"register.json", wireRegister()},
		{"heartbeat.json", Heartbeat{Type: "heartbeat", Inflight: 1, TS: 1768500000}},
		{"result_ok.json", Success("task-1", 12, map[string]any{"results": []float64{0.1}})},
		{"result_err.json", Failure("task-1", 12, "tei down")},
	}
	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			want := readWireFixture(t, tc.fixture)
			got, err := json.Marshal(tc.value)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("%s mismatch\n got: %s\nwant: %s", tc.fixture, got, want)
			}
		})
	}
}

// The register frame must keep sending model_ref: the server drops it, but
// agents use it for the local identity check and older servers ignore it.
func TestRegisterFixtureKeepsModelRef(t *testing.T) {
	raw := readWireFixture(t, "register.json")
	if !bytes.Contains(raw, []byte(`"model_ref":"BAAI/bge-m3"`)) {
		t.Fatalf("register frame lost model_ref: %s", raw)
	}
}

func TestParsesTaskFixture(t *testing.T) {
	var frame ServerMessage
	if err := json.Unmarshal(readWireFixture(t, "task.json"), &frame); err != nil {
		t.Fatalf("Unmarshal task: %v", err)
	}
	if frame.Type != "task" {
		t.Fatalf("type = %q", frame.Type)
	}
	if frame.TaskID != "task-1" || frame.Capability != CapEmbedding ||
		frame.Model != ModelEmbedding || frame.Version != "1.0.0" ||
		frame.Backend != "tei-embed" || frame.DeadlineMS != 15000 {
		t.Fatalf("frame = %+v", frame)
	}
	if !bytes.Equal(frame.Payload, json.RawMessage(`{"model":"bge-m3","input":["hello"]}`)) {
		t.Fatalf("payload = %s", frame.Payload)
	}
}

// TestParsesTaskUploadFrame pins the additive artifact upload property on the
// task frame: an absent upload must stay absent, a present one must parse.
func TestParsesTaskUploadFrame(t *testing.T) {
	raw := []byte(`{"type":"task","task_id":"task-tts-1","capability":"tts",` +
		`"model":"kokoro","version":"1.0.0","backend":"kokoro",` +
		`"payload":{"text":"hello","voice":"af_heart"},"deadline_ms":25000,` +
		`"upload":{"url":"https://artifacts.example.com/jobs/task-tts-1.wav",` +
		`"headers":{"Content-Type":"audio/wav"},"max_bytes":52428800}}`)

	var frame ServerMessage
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("Unmarshal task with upload: %v", err)
	}
	if frame.Capability != CapTTS || frame.Model != ModelTTS {
		t.Fatalf("frame = %+v", frame)
	}
	if frame.Upload == nil {
		t.Fatal("task frame lost upload")
	}
	if frame.Upload.URL != "https://artifacts.example.com/jobs/task-tts-1.wav" ||
		frame.Upload.Headers["Content-Type"] != "audio/wav" ||
		frame.Upload.MaxBytes != 52428800 {
		t.Fatalf("upload = %+v", frame.Upload)
	}

	// A plain TEI task keeps parsing with no upload at all.
	var plain ServerMessage
	if err := json.Unmarshal(readWireFixture(t, "task.json"), &plain); err != nil {
		t.Fatalf("Unmarshal plain task: %v", err)
	}
	if plain.Upload != nil {
		t.Fatalf("plain task carries upload: %+v", plain.Upload)
	}
}

// TestSuccessArtifactFrame pins the artifact reply: metadata replaces the
// inline result payload, and a plain success never grows the new field.
func TestSuccessArtifactFrame(t *testing.T) {
	artifact := Artifact{
		Mime:   "audio/wav",
		Bytes:  123456,
		SHA256: "9f2c4d6e8a0b1c3d5e7f9a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f",
	}
	got, err := json.Marshal(SuccessArtifact("task-tts-1", 812, artifact))
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	want := `{"type":"result","task_id":"task-tts-1","ok":true,"latency_ms":812,` +
		`"artifact":{"mime":"audio/wav","bytes":123456,"sha256":"` + artifact.SHA256 + `"}}`
	if string(got) != want {
		t.Fatalf("artifact result mismatch\n got: %s\nwant: %s", got, want)
	}

	plain, err := json.Marshal(Success("task-1", 12, map[string]any{"results": []float64{0.1}}))
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if bytes.Contains(plain, []byte(`"artifact"`)) {
		t.Fatalf("plain success carries artifact: %s", plain)
	}

	// The artifact result the server sends back parses into ClientResult.
	var reply ClientResult
	if err := json.Unmarshal(got, &reply); err != nil {
		t.Fatalf("Unmarshal artifact result: %v", err)
	}
	if reply.Artifact == nil || *reply.Artifact != artifact || reply.Result != nil {
		t.Fatalf("reply = %+v", reply)
	}
}
