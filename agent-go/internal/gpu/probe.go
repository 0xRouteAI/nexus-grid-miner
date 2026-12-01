package gpu

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// commandRunner runs an external command and returns its stdout.
// Tests inject fakes; production uses exec.CommandContext.
type commandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

func defaultRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

// probeNVMLCLI queries nvidia-smi for NVML-equivalent facts without CGO.
// Source on success is "nvml-cli".
func probeNVMLCLI(ctx context.Context, run commandRunner) (Info, bool) {
	out, err := run(ctx, "nvidia-smi",
		"--query-gpu=uuid,name,memory.total,compute_cap",
		"--format=csv,noheader,nounits",
	)
	if err != nil {
		return Info{}, false
	}
	info, err := parseNVMLCLICSV(firstNonEmptyLine(string(out)))
	if err != nil {
		return Info{}, false
	}
	info.Source = SourceNVMLCLI
	return info, true
}

// probeNvidiaSMI is the ADR-0001 legacy name+memory probe.
func probeNvidiaSMI(ctx context.Context, run commandRunner) (Info, bool) {
	out, err := run(ctx, "nvidia-smi",
		"--query-gpu=name,memory.total",
		"--format=csv,noheader,nounits",
	)
	if err != nil {
		return Info{}, false
	}
	info, err := parseNvidiaSMICSV(firstNonEmptyLine(string(out)))
	if err != nil {
		return Info{}, false
	}
	info.Source = SourceNvidiaSMI
	return info, true
}

// parseNVMLCLICSV parses one CSV line from:
//
//	nvidia-smi --query-gpu=uuid,name,memory.total,compute_cap --format=csv,noheader,nounits
//
// Example: "GPU-abc-..., NVIDIA GeForce RTX 3080, 10240, 8.6"
func parseNVMLCLICSV(line string) (Info, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return Info{}, fmt.Errorf("gpu: empty nvidia-smi nvml-cli line")
	}
	parts := splitCSV(line)
	if len(parts) < 2 {
		return Info{}, fmt.Errorf("gpu: nvml-cli csv needs uuid,name at minimum, got %q", line)
	}
	uuid := strings.TrimSpace(parts[0])
	model := strings.TrimSpace(parts[1])
	if model == "" {
		return Info{}, fmt.Errorf("gpu: nvml-cli empty model in %q", line)
	}
	info := Info{UUID: uuid, Model: model}
	if len(parts) > 2 {
		if v, err := parseVRAMField(parts[2]); err == nil {
			info.VRAMMB = v
		}
	}
	if len(parts) > 3 {
		info.ComputeCapability = strings.TrimSpace(parts[3])
	}
	return info, nil
}

// parseNvidiaSMICSV parses one CSV line from the legacy query:
//
//	nvidia-smi --query-gpu=name,memory.total --format=csv,noheader,nounits
//
// Example: "NVIDIA GeForce RTX 3080, 10240"
func parseNvidiaSMICSV(line string) (Info, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return Info{}, fmt.Errorf("gpu: empty nvidia-smi line")
	}
	parts := splitCSV(line)
	if len(parts) == 0 {
		return Info{}, fmt.Errorf("gpu: nvidia-smi csv empty")
	}
	model := strings.TrimSpace(parts[0])
	if model == "" {
		return Info{}, fmt.Errorf("gpu: nvidia-smi empty model in %q", line)
	}
	info := Info{Model: model}
	if len(parts) > 1 {
		if v, err := parseVRAMField(parts[1]); err == nil {
			info.VRAMMB = v
		}
	}
	return info, nil
}

func parseVRAMField(raw string) (uint64, error) {
	raw = strings.TrimSpace(raw)
	// Tolerate accidental unit suffixes some drivers emit despite nounits.
	for _, suffix := range []string{" MiB", "MiB", " MB", "MB"} {
		raw = strings.TrimSpace(strings.TrimSuffix(raw, suffix))
	}
	return strconv.ParseUint(raw, 10, 64)
}

// splitCSV splits on commas while keeping simple nvidia-smi rows intact.
// GPU names rarely contain commas; if they do, only the last numeric-ish
// fields are memory / compute_cap so we still accept >= 2 parts.
func splitCSV(line string) []string {
	raw := strings.Split(line, ",")
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}
