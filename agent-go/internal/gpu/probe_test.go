package gpu

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestParseNVMLCLICSV(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		line    string
		want    Info
		wantErr bool
	}{
		{
			name: "full fields",
			line: "GPU-11111111-2222-3333-4444-555555555555, NVIDIA GeForce RTX 3080, 10240, 8.6",
			want: Info{
				UUID:              "GPU-11111111-2222-3333-4444-555555555555",
				Model:             "NVIDIA GeForce RTX 3080",
				VRAMMB:            10240,
				ComputeCapability: "8.6",
			},
		},
		{
			name: "whitespace padded",
			line: "  GPU-abc ,  Tesla T4 ,  15360 ,  7.5  ",
			want: Info{
				UUID:              "GPU-abc",
				Model:             "Tesla T4",
				VRAMMB:            15360,
				ComputeCapability: "7.5",
			},
		},
		{
			name: "uuid and name only",
			line: "GPU-only, NVIDIA A100",
			want: Info{UUID: "GPU-only", Model: "NVIDIA A100"},
		},
		{
			name: "memory with MiB suffix",
			line: "GPU-x, NVIDIA RTX 4090, 24564 MiB, 8.9",
			want: Info{
				UUID:              "GPU-x",
				Model:             "NVIDIA RTX 4090",
				VRAMMB:            24564,
				ComputeCapability: "8.9",
			},
		},
		{
			name:    "empty",
			line:    "   ",
			wantErr: true,
		},
		{
			name:    "missing model",
			line:    "GPU-only",
			wantErr: true,
		},
		{
			name:    "blank model",
			line:    "GPU-x,  , 8192, 8.0",
			wantErr: true,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseNVMLCLICSV(tc.line)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestParseNvidiaSMICSV(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		line    string
		want    Info
		wantErr bool
	}{
		{
			name: "name and memory",
			line: "NVIDIA GeForce RTX 3080, 10240",
			want: Info{Model: "NVIDIA GeForce RTX 3080", VRAMMB: 10240},
		},
		{
			name: "name only",
			line: "NVIDIA GeForce GTX 1080",
			want: Info{Model: "NVIDIA GeForce GTX 1080"},
		},
		{
			name: "memory MB suffix",
			line: "Tesla T4, 15360 MB",
			want: Info{Model: "Tesla T4", VRAMMB: 15360},
		},
		{
			name:    "empty",
			line:    "",
			wantErr: true,
		},
		{
			name:    "blank model",
			line:    "  , 8192",
			wantErr: true,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseNvidiaSMICSV(tc.line)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestProbePrecedenceNVMLCLIThenLegacy(t *testing.T) {
	t.Setenv("GPU_UUID", "")
	cfg := testConfig("", 0, false)
	calls := 0
	runner := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		calls++
		query := strings.Join(args, " ")
		if strings.Contains(query, "uuid") {
			return []byte("GPU-prio, NVIDIA A10, 24576, 8.6\n"), nil
		}
		t.Fatalf("legacy probe should not run when nvml-cli succeeds; args=%v", args)
		return nil, errors.New("unreachable")
	}
	info := NewDetector(cfg, runner).Detect(context.Background())
	if info.Source != SourceNVMLCLI {
		t.Fatalf("source=%q want %q", info.Source, SourceNVMLCLI)
	}
	if info.UUID != "GPU-prio" || info.VRAMMB != 24576 || info.ComputeCapability != "8.6" {
		t.Fatalf("unexpected info: %+v", info)
	}
	if calls != 1 {
		t.Fatalf("calls=%d want 1", calls)
	}
}

func TestProbeFallsBackToLegacyNvidiaSMI(t *testing.T) {
	cfg := testConfig("", 0, false)
	runner := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		query := strings.Join(args, " ")
		if strings.Contains(query, "uuid") {
			return nil, errors.New("unsupported query")
		}
		return []byte("NVIDIA GeForce RTX 2080, 8192\n"), nil
	}
	info := NewDetector(cfg, runner).Detect(context.Background())
	if info.Source != SourceNvidiaSMI {
		t.Fatalf("source=%q want %q", info.Source, SourceNvidiaSMI)
	}
	if info.Model != "NVIDIA GeForce RTX 2080" || info.VRAMMB != 8192 {
		t.Fatalf("unexpected info: %+v", info)
	}
}

func TestProbeCommandFailureFallback(t *testing.T) {
	cfg := testConfig("", 4096, true)
	runner := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return nil, errors.New("nvidia-smi: executable file not found")
	}
	info := NewDetector(cfg, runner).Detect(context.Background())
	if info.Source != SourceFallback {
		t.Fatalf("source=%q want %q", info.Source, SourceFallback)
	}
	if info.Model != "Unknown GPU" {
		t.Fatalf("model=%q", info.Model)
	}
	if info.VRAMMB != 4096 {
		t.Fatalf("vram=%d want cfg override 4096", info.VRAMMB)
	}
}

func TestProbeEmptyOutputFallback(t *testing.T) {
	cfg := testConfig("", 0, false)
	runner := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return []byte("\n\n"), nil
	}
	info := NewDetector(cfg, runner).Detect(context.Background())
	if info.Source != SourceFallback {
		t.Fatalf("source=%q want %q (no-GPU empty output)", info.Source, SourceFallback)
	}
}
