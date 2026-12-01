package gpu

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// heldUUIDs tracks locks acquired in this process so a second Acquire for the
// same UUID fails even though Linux flock is process-scoped (same-process
// re-open would otherwise succeed). Cross-process exclusion still uses flock.
var heldUUIDs sync.Map // uuid string → *DeviceLock

// DeviceLock is an exclusive flock keyed by GPU UUID. Close releases it.
type DeviceLock struct {
	uuid string
	file *os.File
}

// Acquire takes an exclusive non-blocking lock for uuid under the default
// lock directory (GPU_LOCK_DIR, else OS user cache nexus-grid/miner/gpu-locks/).
func Acquire(uuid string) (*DeviceLock, error) {
	return AcquireIn(uuid, lockDir())
}

// AcquireIn is like Acquire but places lock files under dir (tests use a temp dir).
func AcquireIn(uuid, dir string) (*DeviceLock, error) {
	uuid = strings.TrimSpace(uuid)
	if uuid == "" {
		return nil, fmt.Errorf("gpu: cannot lock device: empty UUID")
	}
	if dir == "" {
		return nil, fmt.Errorf("gpu: cannot lock device %s: empty lock directory", uuid)
	}

	if _, loaded := heldUUIDs.LoadOrStore(uuid, struct{}{}); loaded {
		return nil, fmt.Errorf("gpu: device %s already locked by this process", uuid)
	}

	if err := os.MkdirAll(dir, 0o750); err != nil {
		heldUUIDs.Delete(uuid)
		return nil, fmt.Errorf("gpu: create lock dir %s: %w", dir, err)
	}

	path := filepath.Join(dir, lockFileName(uuid))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o640)
	if err != nil {
		heldUUIDs.Delete(uuid)
		return nil, fmt.Errorf("gpu: open lock file for %s: %w", uuid, err)
	}

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		heldUUIDs.Delete(uuid)
		return nil, fmt.Errorf("gpu: device %s already locked by another process: %w", uuid, err)
	}

	lock := &DeviceLock{uuid: uuid, file: f}
	heldUUIDs.Store(uuid, lock)
	return lock, nil
}

// UUID returns the locked device identity.
func (l *DeviceLock) UUID() string {
	if l == nil {
		return ""
	}
	return l.uuid
}

// Close releases the exclusive lock. Idempotent.
func (l *DeviceLock) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	err := syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	closeErr := l.file.Close()
	l.file = nil
	heldUUIDs.Delete(l.uuid)
	if err != nil {
		return fmt.Errorf("gpu: unlock %s: %w", l.uuid, err)
	}
	if closeErr != nil {
		return fmt.Errorf("gpu: close lock %s: %w", l.uuid, closeErr)
	}
	return nil
}

func lockDir() string {
	if dir := strings.TrimSpace(os.Getenv("GPU_LOCK_DIR")); dir != "" {
		return dir
	}
	if cache, err := os.UserCacheDir(); err == nil && cache != "" {
		return filepath.Join(cache, "nexus-grid", "miner", "gpu-locks")
	}
	return filepath.Join("data", "gpu-locks")
}

// lockFileName maps a UUID to a safe file name under the lock directory.
func lockFileName(uuid string) string {
	var b strings.Builder
	b.Grow(len(uuid) + 5)
	for _, r := range uuid {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	name := b.String()
	if name == "" {
		name = "unknown"
	}
	return name + ".lock"
}
