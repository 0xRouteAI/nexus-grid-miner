package gpu

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/config"
)

func testConfig(model string, vram uint64, hasVRAM bool) *config.Config {
	return &config.Config{
		GPUModel: model,
		VRAMMB:   vram,
		HasVRAM:  hasVRAM,
	}
}

func TestDetectEnvOverride(t *testing.T) {
	t.Setenv("GPU_UUID", "GPU-env-override-uuid")
	cfg := testConfig("Env GPU Model", 16384, true)
	runner := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		t.Fatal("runner must not be called when GPU_MODEL is set")
		return nil, errors.New("unreachable")
	}
	info := NewDetector(cfg, runner).Detect(context.Background())
	if info.Source != SourceEnv {
		t.Fatalf("source=%q want %q", info.Source, SourceEnv)
	}
	if info.Model != "Env GPU Model" || info.VRAMMB != 16384 {
		t.Fatalf("unexpected info: %+v", info)
	}
	if info.UUID != "GPU-env-override-uuid" {
		t.Fatalf("uuid=%q want GPU_UUID env", info.UUID)
	}
}

func TestDetectEnvOverrideWithoutVRAM(t *testing.T) {
	t.Setenv("GPU_UUID", "")
	cfg := testConfig("Model Only", 999, false)
	info := NewDetector(cfg, func(ctx context.Context, name string, args ...string) ([]byte, error) {
		t.Fatal("runner must not be called")
		return nil, nil
	}).Detect(context.Background())
	if info.VRAMMB != 0 {
		t.Fatalf("vram=%d want 0 when HasVRAM is false", info.VRAMMB)
	}
	if info.Source != SourceEnv {
		t.Fatalf("source=%q", info.Source)
	}
}

func TestUUIDOverrideOnProbe(t *testing.T) {
	t.Setenv("GPU_UUID", "GPU-from-env")
	cfg := testConfig("", 0, false)
	n := 0
	runner := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		n++
		if n == 1 {
			return nil, errors.New("skip nvml-cli")
		}
		return []byte("NVIDIA GeForce RTX 3060, 12288\n"), nil
	}
	info := NewDetector(cfg, runner).Detect(context.Background())
	if info.Source != SourceNvidiaSMI {
		t.Fatalf("source=%q", info.Source)
	}
	if info.UUID != "GPU-from-env" {
		t.Fatalf("uuid=%q want GPU_UUID fill-in", info.UUID)
	}
}

func TestVRAMOverrideOnProbe(t *testing.T) {
	cfg := testConfig("", 7777, true)
	runner := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return []byte("GPU-z, NVIDIA X, 10240, 8.0\n"), nil
	}
	info := NewDetector(cfg, runner).Detect(context.Background())
	if info.VRAMMB != 7777 {
		t.Fatalf("vram=%d want VRAM_MB override 7777", info.VRAMMB)
	}
	if info.Source != SourceNVMLCLI {
		t.Fatalf("source=%q", info.Source)
	}
}

func TestMeetsAdmission(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		vram uint64
		want bool
	}{
		{name: "exactly floor", vram: MinAdmissionVRAMMB, want: true},
		{name: "above floor", vram: 10240, want: true},
		{name: "below floor", vram: 8191, want: false},
		{name: "zero unknown", vram: 0, want: false},
		{name: "half", vram: 4096, want: false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			info := Info{VRAMMB: tc.vram}
			if got := info.MeetsAdmission(); got != tc.want {
				t.Fatalf("MeetsAdmission(%d)=%v want %v", tc.vram, got, tc.want)
			}
		})
	}
}

func TestDescribeIncludesIdentity(t *testing.T) {
	t.Parallel()
	info := Info{
		UUID:              "GPU-abc",
		Model:             "NVIDIA A100",
		VRAMMB:            40960,
		ComputeCapability: "8.0",
		Source:            SourceNVMLCLI,
	}
	got := info.Describe()
	want := "NVIDIA A100 (40960 MB, uuid=GPU-abc, cc=8.0, source=nvml-cli)"
	if got != want {
		t.Fatalf("Describe=%q want %q", got, want)
	}
}

func TestDetectUsesRealGetenvIsolation(t *testing.T) {
	// Ensure tests do not leak GPU_UUID into later cases unexpectedly.
	if err := os.Unsetenv("GPU_UUID"); err != nil {
		t.Fatal(err)
	}
}
