// Package gpu detects the local accelerator and serializes exclusive device use.
package gpu

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/config"
)

// MinAdmissionVRAMMB is the D04 / platform floor (any NVIDIA ≥ 8 GiB).
const MinAdmissionVRAMMB uint64 = 8192

// Info describes the accelerator advertised at registration.
type Info struct {
	Model  string
	UUID   string
	Index  int
	VRAMMB uint64
	Source string
}

// Detect resolves GPU information with this precedence:
// env override -> nvidia-smi (selected by GPU_DEVICE) -> fallback.
//
// NVML (optional build tag `nvml`) is preferred over nvidia-smi when available;
// default CI/release builds stay pure Go / CGO-free.
func Detect(cfg *config.Config) Info {
	device := selectedDevice()
	if cfg.GPUModel != "" {
		var vram uint64
		if cfg.HasVRAM {
			vram = cfg.VRAMMB
		}
		info := Info{
			Model:  cfg.GPUModel,
			VRAMMB: vram,
			Index:  device,
			Source: "env",
			UUID:   envOptional("GPU_UUID"),
		}
		if info.UUID == "" {
			info.UUID = syntheticUUID(device, info.Model)
		}
		return info
	}

	if info, ok := detectNVML(device); ok {
		if cfg.HasVRAM {
			info.VRAMMB = cfg.VRAMMB
		}
		return info
	}

	if info, ok := queryNvidiaSmi(device); ok {
		if cfg.HasVRAM {
			info.VRAMMB = cfg.VRAMMB
		}
		return info
	}

	return Info{
		Model:  "Unknown GPU",
		VRAMMB: cfg.VRAMMB,
		Index:  device,
		UUID:   syntheticUUID(device, "Unknown GPU"),
		Source: "fallback",
	}
}

// MeetsAdmissionVRAM reports whether VRAM satisfies the D04 floor.
func (i Info) MeetsAdmissionVRAM() bool {
	return i.VRAMMB >= MinAdmissionVRAMMB
}

// Describe is used for the startup log line.
func (i Info) Describe() string {
	uuid := i.UUID
	if uuid == "" {
		uuid = "-"
	}
	return fmt.Sprintf("%s index=%d uuid=%s (%d MB, source=%s)", i.Model, i.Index, uuid, i.VRAMMB, i.Source)
}

func selectedDevice() int {
	raw := strings.TrimSpace(os.Getenv("GPU_DEVICE"))
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func envOptional(key string) string {
	return strings.TrimSpace(os.Getenv(key))
}

func syntheticUUID(index int, model string) string {
	safe := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		default:
			return '-'
		}
	}, model)
	return fmt.Sprintf("gpu-index-%d-%s", index, strings.ToLower(safe))
}
