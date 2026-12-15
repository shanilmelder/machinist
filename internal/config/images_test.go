package config

import (
	"slices"
	"strings"
	"testing"
)

func TestImageAllowedMatchesExactImagesAndPrefixes(t *testing.T) {
	patterns := []string{"registry.example.com/team/*", "ghcr.io/acme/rust:1.92"}
	for image, want := range map[string]bool{
		"registry.example.com/team/rust:1.92":                              true,
		"registry.example.com/team/node@sha256:" + strings.Repeat("a", 64): true,
		"registry.example.com/teammate/rust:1.92":                          false,
		"registry.example.com.evil/team/rust:1.92":                         false,
		"ghcr.io/acme/rust:1.92":                                           true,
		"ghcr.io/acme/rust:1.93":                                           false,
		"ghcr.io/acme/rust":                                                false,
		"":                                                                 false,
	} {
		if got := ImageAllowed(patterns, image); got != want {
			t.Errorf("ImageAllowed(%q) = %v, want %v", image, got, want)
		}
	}
	if !ImageAllowed([]string{"*"}, "anything:latest") {
		t.Error("* allows every image")
	}
	if ImageAllowed(nil, "anything:latest") {
		t.Error("no patterns allow no image")
	}
}

func TestValidImageRefusesWhatDockerCouldReadAsAFlag(t *testing.T) {
	for _, image := range []string{"rust:1.92", "registry.example.com:5000/team/rust:1.92", "rust@sha256:" + strings.Repeat("0", 64)} {
		if err := ValidImage(image); err != nil {
			t.Errorf("ValidImage(%q) = %v", image, err)
		}
	}
	for _, image := range []string{"", "--privileged", "rust 1.92", "rust:1.92\n", "rust;rm", strings.Repeat("a", maxImageLength+1)} {
		if err := ValidImage(image); err == nil {
			t.Errorf("ValidImage(%q) accepted it", image)
		}
	}
}

func TestNormalizeImagePatternsTrimsDeduplicatesAndChecks(t *testing.T) {
	got, err := NormalizeImagePatterns([]string{" registry.example.com/team/* ", "registry.example.com/team/*", "", "*"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"registry.example.com/team/*", "*"}; !slices.Equal(got, want) {
		t.Fatalf("patterns = %v, want %v", got, want)
	}
	for _, bad := range []string{"registry.example.com/*/rust", "-x*", "rust 1.92"} {
		if _, err := NormalizeImagePatterns([]string{bad}); err == nil {
			t.Errorf("pattern %q accepted", bad)
		}
	}
	if _, err := NormalizeImagePatterns(make([]string, maxImagePatterns+1)); err == nil {
		t.Error("too many patterns accepted")
	}
}

func TestADockerRunnerChecksItsAllowedImages(t *testing.T) {
	runner := Docker{Image: "machinist/runner:1", AllowedImages: []string{"registry.example.com/*/rust"}}.WithDefaults()
	if err := runner.Validate(); err == nil || !strings.Contains(err.Error(), "docker.allowed_images") {
		t.Fatalf("Validate() = %v", err)
	}
	runner = Docker{Image: "machinist/runner:1", AllowedImages: []string{" registry.example.com/team/* ", "registry.example.com/team/*"}}.WithDefaults()
	if err := runner.Validate(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(runner.AllowedImages, []string{"registry.example.com/team/*"}) {
		t.Fatalf("allowed images = %v", runner.AllowedImages)
	}
	if got := (Runner{Docker: &runner}).AllowedImages(); !slices.Equal(got, runner.AllowedImages) {
		t.Fatalf("runner allowed images = %v", got)
	}
	if got := (Runner{}).AllowedImages(); got != nil {
		t.Fatalf("a local runner allows %v", got)
	}
}
