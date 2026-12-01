package gpu

import (
	"path/filepath"
	"testing"

	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/config"
)

func TestDetectEnvOverride(t *testing.T) {
	t.Setenv("GPU_DEVICE", "1")
	t.Setenv("GPU_UUID", "GPU-ENV-UUID")
	info := Detect(&config.Config{GPUModel: "Test GPU", VRAMMB: 24576, HasVRAM: true})
	if info.Source != "env" {
		t.Fatalf("source=%s", info.Source)
	}
	if info.Index != 1 || info.UUID != "GPU-ENV-UUID" || info.VRAMMB != 24576 {
		t.Fatalf("info=%+v", info)
	}
	if !info.MeetsAdmissionVRAM() {
		t.Fatal("expected admission VRAM ok")
	}
}

func TestMeetsAdmissionVRAM(t *testing.T) {
	if (Info{VRAMMB: 8191}).MeetsAdmissionVRAM() {
		t.Fatal("8GiB-1 should fail")
	}
	if !(Info{VRAMMB: 8192}).MeetsAdmissionVRAM() {
		t.Fatal("8GiB should pass")
	}
}

func TestParseSmiLine(t *testing.T) {
	info, ok := parseSmiLine("0, GPU-ABC, NVIDIA GeForce RTX 4090, 24564")
	if !ok {
		t.Fatal("parse failed")
	}
	if info.Index != 0 || info.UUID != "GPU-ABC" || info.Model != "NVIDIA GeForce RTX 4090" || info.VRAMMB != 24564 {
		t.Fatalf("info=%+v", info)
	}
}

func TestParseSmiLineBad(t *testing.T) {
	if _, ok := parseSmiLine(""); ok {
		t.Fatal("expected fail")
	}
	if _, ok := parseSmiLine("x, GPU-A, Name, 1"); ok {
		t.Fatal("expected bad index fail")
	}
}

func TestAcquireLockContention(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NEXUS_GPU_LOCK_DIR", dir)
	uuid := "GPU-TEST-LOCK-1"

	first, err := AcquireLock(uuid)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	defer first.Unlock()

	if _, err := AcquireLock(uuid); err != ErrDeviceBusy {
		t.Fatalf("second acquire err=%v want ErrDeviceBusy", err)
	}

	other, err := AcquireLock("GPU-TEST-LOCK-2")
	if err != nil {
		t.Fatalf("other device: %v", err)
	}
	defer other.Unlock()

	if err := first.Unlock(); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	again, err := AcquireLock(uuid)
	if err != nil {
		t.Fatalf("re-acquire: %v", err)
	}
	_ = again.Unlock()

	if got := LockPathFor(uuid); filepath.Dir(got) != dir {
		t.Fatalf("lock path dir=%s", got)
	}
}

func TestAcquireForInfo(t *testing.T) {
	t.Setenv("NEXUS_GPU_LOCK_DIR", t.TempDir())
	lock, err := AcquireForInfo(Info{UUID: "GPU-INFO-1", Model: "x", VRAMMB: 8192})
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
}

func TestAcquireEmptyUUID(t *testing.T) {
	if _, err := AcquireLock("  "); err == nil {
		t.Fatal("expected error")
	}
}

func TestDescribe(t *testing.T) {
	s := Info{Model: "M", Index: 2, UUID: "U", VRAMMB: 1, Source: "env"}.Describe()
	if s == "" {
		t.Fatal("empty describe")
	}
}
