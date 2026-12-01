package gpu

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeviceLockAcquireReleaseReacquire(t *testing.T) {
	dir := t.TempDir()
	uuid := "GPU-lock-test-aaaa-bbbb-cccc-dddddddddddd"

	first, err := AcquireIn(uuid, dir)
	if err != nil {
		t.Fatalf("first AcquireIn: %v", err)
	}
	if first.UUID() != uuid {
		t.Fatalf("UUID=%q", first.UUID())
	}

	_, err = AcquireIn(uuid, dir)
	if err == nil {
		t.Fatal("second AcquireIn in same process must fail")
	}
	if !strings.Contains(err.Error(), "already locked") {
		t.Fatalf("error should mention already locked, got: %v", err)
	}

	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Idempotent close.
	if err := first.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}

	again, err := AcquireIn(uuid, dir)
	if err != nil {
		t.Fatalf("reacquire after release: %v", err)
	}
	defer again.Close()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".lock") {
		t.Fatalf("lock files = %v", entries)
	}
}

func TestDeviceLockEmptyUUID(t *testing.T) {
	_, err := AcquireIn("  ", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "empty UUID") {
		t.Fatalf("want empty UUID error, got %v", err)
	}
}

func TestDeviceLockCrossProcess(t *testing.T) {
	dir := t.TempDir()
	uuid := "GPU-cross-process-uuid"

	parent, err := AcquireIn(uuid, dir)
	if err != nil {
		t.Fatalf("parent lock: %v", err)
	}
	defer parent.Close()

	// Child process attempts the same lock via a tiny helper compiled as `go test` subprocess.
	cmd := exec.Command(os.Args[0], "-test.run", "^TestDeviceLockCrossProcessChild$", "-test.v")
	cmd.Env = append(os.Environ(),
		"GPU_LOCK_TEST_DIR="+dir,
		"GPU_LOCK_TEST_UUID="+uuid,
		"GPU_LOCK_TEST_CHILD=1",
	)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("child should fail to acquire; output:\n%s", out)
	}
	if !strings.Contains(string(out), "already locked") && !strings.Contains(string(out), "CHILD_LOCK_DENIED") {
		t.Fatalf("child output missing lock denial:\n%s", out)
	}
}

func TestDeviceLockCrossProcessChild(t *testing.T) {
	if os.Getenv("GPU_LOCK_TEST_CHILD") != "1" {
		t.Skip("child-only")
	}
	dir := os.Getenv("GPU_LOCK_TEST_DIR")
	uuid := os.Getenv("GPU_LOCK_TEST_UUID")
	_, err := AcquireIn(uuid, dir)
	if err == nil {
		t.Fatal("CHILD_LOCK_UNEXPECTED_SUCCESS")
	}
	t.Log("CHILD_LOCK_DENIED:", err)
	// Force non-zero exit for the parent assertion path when -test.v is used:
	// the parent checks CombinedOutput error; a failing child test provides that.
	t.Fail()
}

func TestLockFileNameSanitizes(t *testing.T) {
	t.Parallel()
	name := lockFileName(`GPU-abc/../evil;rm`)
	if strings.Contains(name, "/") || strings.Contains(name, ";") || strings.Contains(name, "..") {
		t.Fatalf("unsafe lock name: %q", name)
	}
	if !strings.HasSuffix(name, ".lock") {
		t.Fatalf("suffix: %q", name)
	}
	if filepath.Base(name) != name {
		t.Fatalf("not a base name: %q", name)
	}
}

func TestLockDirEnvOverride(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GPU_LOCK_DIR", dir)
	got := lockDir()
	if got != dir {
		t.Fatalf("lockDir=%q want %q", got, dir)
	}
}

func TestAcquireDefaultUsesLockDir(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GPU_LOCK_DIR", dir)
	uuid := "GPU-default-dir"
	lock, err := Acquire(uuid)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	path := filepath.Join(dir, lockFileName(uuid))
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected lock file at %s: %v", path, err)
	}
}

func TestDeviceLockDistinctUUIDs(t *testing.T) {
	dir := t.TempDir()
	a, err := AcquireIn("GPU-a", dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := AcquireIn("GPU-b", dir)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
}
