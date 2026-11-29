package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalStatePathHonorsOverride(t *testing.T) {
	want := filepath.Join(t.TempDir(), "custom-state.db")
	t.Setenv("LOCAL_STATE_PATH", "  "+want+"  ")

	if got := localStatePath(); got != want {
		t.Fatalf("localStatePath() = %q, want %q", got, want)
	}
}

func TestLocalStatePathDefaultsToUserCache(t *testing.T) {
	t.Setenv("LOCAL_STATE_PATH", "")

	got := localStatePath()
	if filepath.Base(got) != "localstate.db" {
		t.Fatalf("localStatePath() = %q, want a localstate.db path", got)
	}
	if dir, err := os.UserCacheDir(); err == nil && dir != "" {
		if !strings.HasPrefix(got, dir+string(filepath.Separator)) {
			t.Fatalf("localStatePath() = %q, want it under %q", got, dir)
		}
	}
}
