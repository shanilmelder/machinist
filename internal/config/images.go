package config

import (
	"fmt"
	"slices"
	"strings"
)

// maxImageLength bounds an image reference, which docker accepts up to about
// this long anyway.
const maxImageLength = 512

// ValidImage checks that image is a container image reference safe to pass to
// docker run, such as registry.example.com/team/rust:1.92 or one pinned by
// digest. It rejects anything that could be read as a flag or a second
// argument.
func ValidImage(image string) error {
	switch {
	case image == "":
		return fmt.Errorf("image is empty")
	case len(image) > maxImageLength:
		return fmt.Errorf("image is longer than %d characters", maxImageLength)
	case !dockerImagePattern.MatchString(image):
		return fmt.Errorf("invalid image %q: use a reference such as registry.example.com/team/rust:1.92", image)
	}
	return nil
}

// validImagePattern checks one allowed_images entry: an image reference, or
// one that ends in * to allow every image that starts with what comes before.
func validImagePattern(pattern string) error {
	if pattern == "*" {
		return nil
	}
	if err := ValidImage(strings.TrimSuffix(pattern, "*")); err != nil {
		return err
	}
	if strings.Contains(strings.TrimSuffix(pattern, "*"), "*") {
		return fmt.Errorf("invalid pattern %q: * may only come last", pattern)
	}
	return nil
}

// ImageAllowed reports whether a runner that allows patterns may run a job in
// image. A pattern is an exact image reference, or one ending in * that allows
// every image starting with the rest: registry.example.com/team/* allows any
// image under team, and * allows any image at all.
func ImageAllowed(patterns []string, image string) bool {
	if image == "" {
		return false
	}
	for _, pattern := range patterns {
		if prefix, wildcard := strings.CutSuffix(pattern, "*"); wildcard {
			if strings.HasPrefix(image, prefix) {
				return true
			}
		} else if pattern == image {
			return true
		}
	}
	return false
}

// maxImagePatterns bounds how many allowed_images a runner may report.
const maxImagePatterns = 64

// NormalizeImagePatterns trims and deduplicates allowed_images patterns, as a
// runner reports them, and checks each one.
func NormalizeImagePatterns(patterns []string) ([]string, error) {
	if len(patterns) > maxImagePatterns {
		return nil, fmt.Errorf("at most %d patterns are allowed", maxImagePatterns)
	}
	normalized := make([]string, 0, len(patterns))
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" || slices.Contains(normalized, pattern) {
			continue
		}
		if err := validImagePattern(pattern); err != nil {
			return nil, err
		}
		normalized = append(normalized, pattern)
	}
	return normalized, nil
}
