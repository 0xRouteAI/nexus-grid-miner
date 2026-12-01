//go:build nvml

package gpu

// detectNVML is the optional NVML path. This build requires CGO and a local
// libnvidia-ml; CI does not enable the nvml tag. Wire a real binding in a
// follow-up when CGO images are approved — keep the symbol stable for Detect.
func detectNVML(device int) (Info, bool) {
	// Placeholder: prefer nvidia-smi until an approved NVML binding lands.
	_ = device
	return Info{}, false
}
