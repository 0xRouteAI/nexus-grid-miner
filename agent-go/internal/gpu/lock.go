package gpu

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var (
	// ErrDeviceBusy means another process already holds the exclusive lock.
	ErrDeviceBusy = errors.New("gpu: device already locked by another process")
	// ErrLockUnsupported means this OS cannot flock the device lock file.
	ErrLockUnsupported = errors.New("gpu: exclusive device lock unsupported on this OS")
)

// DeviceLock is an exclusive, process-scoped claim on one GPU UUID.
type DeviceLock struct {
	UUID string
	path string
	file *os.File
}

// LockPathFor returns the lock file path for a UUID (exported for tests).
func LockPathFor(uuid string) string {
	safe := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '_'
		}
	}, strings.TrimSpace(uuid))
	if safe == "" {
		safe = "unknown"
	}
	dir := os.Getenv("NEXUS_GPU_LOCK_DIR")
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "nexus-grid-gpu-locks")
	}
	return filepath.Join(dir, "gpu-"+safe+".lock")
}

// AcquireLock takes an exclusive non-blocking lock for the device UUID.
// Callers must Unlock (or rely on process exit) when finished.
func AcquireLock(uuid string) (*DeviceLock, error) {
	uuid = strings.TrimSpace(uuid)
	if uuid == "" {
		return nil, fmt.Errorf("gpu: empty device uuid")
	}
	path := LockPathFor(uuid)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("gpu: create lock dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("gpu: open lock file: %w", err)
	}
	if err := tryExclusiveLock(f); err != nil {
		_ = f.Close()
		if errors.Is(err, ErrDeviceBusy) || errors.Is(err, ErrLockUnsupported) {
			return nil, err
		}
		return nil, fmt.Errorf("gpu: flock: %w", err)
	}
	_, _ = f.WriteString(fmt.Sprintf("pid=%d\n", os.Getpid()))
	return &DeviceLock{UUID: uuid, path: path, file: f}, nil
}

// Unlock releases the exclusive device lock.
func (l *DeviceLock) Unlock() error {
	if l == nil || l.file == nil {
		return nil
	}
	err := unlockFile(l.file)
	closeErr := l.file.Close()
	l.file = nil
	if err != nil {
		return err
	}
	return closeErr
}

// AcquireForInfo locks using Info.UUID (required for MA02 same-card refusal).
func AcquireForInfo(info Info) (*DeviceLock, error) {
	return AcquireLock(info.UUID)
}
