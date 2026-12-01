//go:build !nvml

package gpu

// detectNVML is a no-op without the nvml build tag (default CI / CGO-free builds).
func detectNVML(device int) (Info, bool) {
	_ = device
	return Info{}, false
}
