package gpu

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// queryNvidiaSmi runs nvidia-smi and selects the GPU_DEVICE row (default 0).
func queryNvidiaSmi(device int) (Info, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	out, err := exec.CommandContext(
		ctx,
		"nvidia-smi",
		"--query-gpu=index,uuid,name,memory.total",
		"--format=csv,noheader,nounits",
	).Output()
	if err != nil {
		return Info{}, false
	}

	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for _, line := range lines {
		info, ok := parseSmiLine(line)
		if !ok {
			continue
		}
		if info.Index == device {
			info.Source = "nvidia-smi"
			return info, true
		}
	}
	return Info{}, false
}

func parseSmiLine(line string) (Info, bool) {
	parts := splitCSV(line)
	if len(parts) < 3 {
		return Info{}, false
	}
	index, err := strconv.Atoi(parts[0])
	if err != nil || index < 0 {
		return Info{}, false
	}
	uuid := parts[1]
	model := parts[2]
	if model == "" {
		return Info{}, false
	}
	var vram uint64
	if len(parts) > 3 {
		if parsed, convErr := strconv.ParseUint(parts[3], 10, 64); convErr == nil {
			vram = parsed
		}
	}
	if uuid == "" {
		uuid = syntheticUUID(index, model)
	}
	return Info{Index: index, UUID: uuid, Model: model, VRAMMB: vram}, true
}

func splitCSV(line string) []string {
	raw := strings.Split(line, ",")
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}
