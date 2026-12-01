package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// VerifyWeights checks every weights.files entry under rootDir against its
// published lowercase hex SHA-256. Missing, unreadable, or mismatched files
// fail closed. This only verifies a local cache; it never fetches or ships
// weight bytes.
func VerifyWeights(model ModelEntry, rootDir string) error {
	rootDir = strings.TrimSpace(rootDir)
	if rootDir == "" {
		return fmt.Errorf("manifest: weight root directory is empty")
	}
	rootAbs, err := filepath.Abs(rootDir)
	if err != nil {
		return fmt.Errorf("manifest: resolve weight root: %w", err)
	}
	info, err := os.Stat(rootAbs)
	if err != nil {
		return fmt.Errorf("manifest: weight root %q: %w", rootAbs, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("manifest: weight root %q is not a directory", rootAbs)
	}
	if len(model.Weights.Files) == 0 {
		return fmt.Errorf("manifest: model %q has no weight files", model.Slug)
	}

	for _, file := range model.Weights.Files {
		if err := verifyOneWeight(rootAbs, file); err != nil {
			return fmt.Errorf("manifest: model %q: %w", model.Slug, err)
		}
	}
	return nil
}

func verifyOneWeight(rootAbs string, file WeightFile) error {
	rel := filepath.Clean(filepath.FromSlash(file.Path))
	if rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return fmt.Errorf("unsafe weight path %q", file.Path)
	}
	full := filepath.Join(rootAbs, rel)
	fullAbs, err := filepath.Abs(full)
	if err != nil {
		return fmt.Errorf("resolve %q: %w", file.Path, err)
	}
	relToRoot, err := filepath.Rel(rootAbs, fullAbs)
	if err != nil || strings.HasPrefix(relToRoot, "..") {
		return fmt.Errorf("weight path %q escapes root", file.Path)
	}

	f, err := os.Open(fullAbs)
	if err != nil {
		return fmt.Errorf("open %q: %w", file.Path, err)
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat %q: %w", file.Path, err)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%q is not a regular file", file.Path)
	}

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("hash %q: %w", file.Path, err)
	}
	got := hex.EncodeToString(h.Sum(nil))
	want := strings.ToLower(strings.TrimSpace(file.SHA256))
	if !sha256HexRE.MatchString(want) {
		return fmt.Errorf("%q published sha256 is not lowercase hex", file.Path)
	}
	if got != want {
		return fmt.Errorf("%q digest mismatch", file.Path)
	}
	return nil
}
