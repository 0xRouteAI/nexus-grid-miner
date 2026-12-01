package manifest

import (
	"fmt"
	"strconv"
	"strings"
)

type computeCap struct {
	major int
	minor int
}

func (c computeCap) less(o computeCap) bool {
	if c.major != o.major {
		return c.major < o.major
	}
	return c.minor < o.minor
}

func (c computeCap) lessOrEqual(o computeCap) bool {
	return c.less(o) || c == o
}

type archSpan struct {
	min computeCap
	max computeCap
	tag string
}

func parseComputeCapability(s string) (computeCap, error) {
	s = strings.TrimSpace(s)
	parts := strings.Split(s, ".")
	if len(parts) != 2 {
		return computeCap{}, fmt.Errorf("want X.Y, got %q", s)
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return computeCap{}, fmt.Errorf("want X.Y, got %q", s)
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return computeCap{}, fmt.Errorf("want X.Y, got %q", s)
	}
	if major < 0 || minor < 0 {
		return computeCap{}, fmt.Errorf("want non-negative X.Y, got %q", s)
	}
	return computeCap{major: major, minor: minor}, nil
}

func ensureDisjoint(spans []archSpan) error {
	for i := 0; i < len(spans); i++ {
		for j := i + 1; j < len(spans); j++ {
			a, b := spans[i], spans[j]
			// closed intervals overlap when a.min <= b.max && b.min <= a.max
			if a.min.lessOrEqual(b.max) && b.min.lessOrEqual(a.max) {
				return fmt.Errorf("overlapping image_by_arch ranges %q and %q", a.tag, b.tag)
			}
		}
	}
	return nil
}

// SelectRuntime picks the unique image_by_arch entry for computeCapability
// (NVIDIA compute capability as "X.Y", e.g. "8.6"). Overlapping published
// ranges are a hard error even when only one would match. Missing match fails closed.
func SelectRuntime(model ModelEntry, computeCapability string) (tag, digest string, err error) {
	cc, err := parseComputeCapability(computeCapability)
	if err != nil {
		return "", "", fmt.Errorf("manifest: compute capability: %w", err)
	}
	if len(model.Runtime.ImageByArch) == 0 {
		return "", "", fmt.Errorf("manifest: model %q has no image_by_arch", model.Slug)
	}

	spans := make([]archSpan, 0, len(model.Runtime.ImageByArch))
	var matches []ImageByArch
	for _, img := range model.Runtime.ImageByArch {
		min, err := parseComputeCapability(img.ComputeCapabilityMin)
		if err != nil {
			return "", "", fmt.Errorf("manifest: model %q image min: %w", model.Slug, err)
		}
		max, err := parseComputeCapability(img.ComputeCapabilityMax)
		if err != nil {
			return "", "", fmt.Errorf("manifest: model %q image max: %w", model.Slug, err)
		}
		if max.less(min) {
			return "", "", fmt.Errorf("manifest: model %q image range max < min", model.Slug)
		}
		spans = append(spans, archSpan{min: min, max: max, tag: img.Tag})
		if min.lessOrEqual(cc) && cc.lessOrEqual(max) {
			matches = append(matches, img)
		}
	}
	if err := ensureDisjoint(spans); err != nil {
		return "", "", fmt.Errorf("manifest: model %q: %w", model.Slug, err)
	}
	if len(matches) == 0 {
		return "", "", fmt.Errorf("manifest: model %q has no image for compute capability %s", model.Slug, computeCapability)
	}
	if len(matches) > 1 {
		return "", "", fmt.Errorf("manifest: model %q has %d images for compute capability %s", model.Slug, len(matches), computeCapability)
	}
	return matches[0].Tag, matches[0].Digest, nil
}
