// Package gpu detects the local accelerator and serializes exclusive device use.
//
// Detection precedence (ADR-0001 compatible):
//
//	env override → NVML-backed probe (nvml-cli) → nvidia-smi → fallback
//
// CGO stays disabled: "NVML" facts come from nvidia-smi queries that expose
// UUID / memory / name / compute_cap. Source labels are "env", "nvml-cli",
// "nvidia-smi", or "fallback".
//
// Env overrides used inside this package only (config still owns GPU_MODEL /
// VRAM_MB via *config.Config):
//
//	GPU_UUID     — optional device UUID for tests/dev
//	GPU_LOCK_DIR — optional directory for exclusive lock files
package gpu

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/config"
)

// Source labels recorded on Info.Source.
const (
	SourceEnv       = "env"
	SourceNVMLCLI   = "nvml-cli"   // nvidia-smi queries exposing NVML facts (no CGO)
	SourceNvidiaSMI = "nvidia-smi" // ADR-0001 legacy name+memory query
	SourceFallback  = "fallback"
)

// MinAdmissionVRAMMB is the ADR-0010 floor for paid-task admission (8 GiB).
const MinAdmissionVRAMMB uint64 = 8192

// Info describes the accelerator advertised at registration and used for
// local admission / exclusive locking.
type Info struct {
	UUID              string
	Model             string
	VRAMMB            uint64
	ComputeCapability string // e.g. "8.6" when the probe exposes it
	Source            string
}

// MeetsAdmission reports whether VRAM meets the ADR-0010 admission floor.
// Callers use this without changing other packages; unknown/zero VRAM fails.
func (i Info) MeetsAdmission() bool {
	return i.VRAMMB >= MinAdmissionVRAMMB
}

// Describe is used for the startup log line.
func (i Info) Describe() string {
	extra := ""
	if i.UUID != "" {
		extra += ", uuid=" + i.UUID
	}
	if i.ComputeCapability != "" {
		extra += ", cc=" + i.ComputeCapability
	}
	return fmt.Sprintf("%s (%d MB%s, source=%s)", i.Model, i.VRAMMB, extra, i.Source)
}

// Detector discovers GPU facts. Production code uses DefaultDetector; tests
// inject fakes that return fixed Info values.
type Detector interface {
	Detect(ctx context.Context) Info
}

// DefaultDetector walks env → nvml-cli → nvidia-smi → fallback.
type DefaultDetector struct {
	cfg    *config.Config
	runner commandRunner
}

// NewDetector builds the production detector. runner may be nil to use
// exec.CommandContext; tests pass a fake runner.
func NewDetector(cfg *config.Config, runner commandRunner) *DefaultDetector {
	if runner == nil {
		runner = defaultRunner
	}
	return &DefaultDetector{cfg: cfg, runner: runner}
}

// Detect implements Detector.
func (d *DefaultDetector) Detect(ctx context.Context) Info {
	if d.cfg == nil {
		d.cfg = &config.Config{}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	if info, ok := detectFromEnv(d.cfg); ok {
		return applyUUIDOverride(info)
	}

	if info, ok := probeNVMLCLI(ctx, d.runner); ok {
		info = applyVRAMOverride(info, d.cfg)
		return applyUUIDOverride(info)
	}

	if info, ok := probeNvidiaSMI(ctx, d.runner); ok {
		info = applyVRAMOverride(info, d.cfg)
		return applyUUIDOverride(info)
	}

	return applyUUIDOverride(Info{
		Model:  "Unknown GPU",
		VRAMMB: d.cfg.VRAMMB,
		Source: SourceFallback,
	})
}

// Detect resolves GPU information with ADR-0001 precedence using the default
// detector and a short timeout.
func Detect(cfg *config.Config) Info {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return NewDetector(cfg, nil).Detect(ctx)
}

func detectFromEnv(cfg *config.Config) (Info, bool) {
	if cfg.GPUModel == "" {
		return Info{}, false
	}
	var vram uint64
	if cfg.HasVRAM {
		vram = cfg.VRAMMB
	}
	return Info{
		UUID:   strings.TrimSpace(os.Getenv("GPU_UUID")),
		Model:  cfg.GPUModel,
		VRAMMB: vram,
		Source: SourceEnv,
	}, true
}

func applyVRAMOverride(info Info, cfg *config.Config) Info {
	if cfg != nil && cfg.HasVRAM {
		info.VRAMMB = cfg.VRAMMB
	}
	return info
}

// applyUUIDOverride fills Info.UUID from GPU_UUID when the probe left it empty.
// Documented in the package comment; kept inside this package only.
func applyUUIDOverride(info Info) Info {
	if info.UUID == "" {
		if u := strings.TrimSpace(os.Getenv("GPU_UUID")); u != "" {
			info.UUID = u
		}
	}
	return info
}
