package ship

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// skippedTestMarker pairs a substring found in an added test line with the
// short label shown in the tripwire reason.
type skippedTestMarker struct {
	needle string
	label  string
}

var skippedTestMarkers = []skippedTestMarker{
	{needle: "t.Skip(", label: "t.Skip"},
	{needle: "t.Skipf(", label: "t.Skipf"},
	{needle: "t.SkipNow(", label: "t.SkipNow"},
	{needle: "b.Skip(", label: "b.Skip"},
	{needle: "b.Skipf(", label: "b.Skipf"},
	{needle: "b.SkipNow(", label: "b.SkipNow"},
	{needle: "it.skip(", label: "it.skip"},
	{needle: "test.skip(", label: "test.skip"},
	{needle: "describe.skip(", label: "describe.skip"},
	{needle: "xit(", label: "xit"},
	{needle: "xtest(", label: "xtest"},
	{needle: "xdescribe(", label: "xdescribe"},
	{needle: "@pytest.mark.skip", label: "@pytest.mark.skip"},
	{needle: "@unittest.skip", label: "@unittest.skip"},
	{needle: "pytest.skip(", label: "pytest.skip"},
	{needle: "#[ignore", label: "#[ignore]"},
}

// xUnit skips a test through an attribute's Skip property, such as
// [Fact(Skip = "flaky")] or [InlineData(1, Skip = "flaky")], and, from v3, by
// calling Assert.Skip, Assert.SkipWhen or Assert.SkipUnless. These are only
// looked for in C# files.
var (
	xunitSkipAttribute = regexp.MustCompile(`\[[^\]]*\bSkip\s*=[^=]`)
	xunitSkipCall      = regexp.MustCompile(`\bAssert\.Skip(When|Unless)?\s*\(`)
)

// CheckTripwire runs deterministic checks on the branch diff against base
// (defaulting to origin/HEAD) that no LLM judgment can override:
//   - changes to CI/CD workflow files (.github/workflows/) and Azure Pipelines
//     files (azure-pipelines*.yml, .azure-pipelines/)
//   - changes to the merge policy (.machinist/merge-policy.md, MERGE_POLICY.md)
//   - changes to database/SQL migration files
//   - added skipped/disabled tests in test files
func CheckTripwire(ctx context.Context, git Git, base string) ([]string, error) {
	if base == "" {
		base = "origin/HEAD"
	}
	diffRange := base + "...HEAD"
	// Disable rename detection so renaming a protected file out of its folder
	// (e.g. .github/workflows/ci.yml -> ci.yml.disabled) still surfaces the
	// protected source path as a deletion, and use -z so non-ASCII paths are
	// never quoted or escaped by core.quotePath.
	namesOut, err := gitOutput(ctx, git, "diff", "--no-renames", "--name-only", "-z", diffRange)
	if err != nil {
		return nil, fmt.Errorf("tripwire could not inspect changed files: %w", err)
	}
	var findings []string
	var testFiles []string
	for path := range strings.SplitSeq(namesOut, "\x00") {
		if path == "" {
			continue
		}
		if reason := protectedPathReason(path); reason != "" && !slices.Contains(findings, reason) {
			findings = append(findings, reason)
		}
		if isTestFile(path) && !slices.Contains(testFiles, path) {
			testFiles = append(testFiles, path)
		}
	}
	if len(testFiles) > 0 {
		args := append([]string{"diff", "--no-renames", "--unified=0", "--no-color", diffRange, "--"}, testFiles...)
		patchOut, err := gitOutput(ctx, git, args...)
		if err != nil {
			return nil, fmt.Errorf("tripwire could not inspect test diff: %w", err)
		}
		findings = append(findings, findSkippedTests(patchOut)...)
	}
	return findings, nil
}

// ApplyTripwire forces human_review with high risk when findings is non-empty,
// and rewrites merge-gate.json in control so downstream merge checks enforce it.
func ApplyTripwire(control string, gate Gate, findings []string) (Gate, error) {
	if len(findings) == 0 {
		return gate, nil
	}
	reason := "Tripwire: " + strings.Join(findings, "; ")
	runes := []rune(reason)
	if len(runes) > maxGateReasonRunes {
		reason = string(runes[:maxGateReasonRunes-1]) + "…"
	}
	overridden := Gate{
		Decision: GateHumanReview,
		Risk:     RiskHigh,
		Reason:   reason,
		Tripwire: true,
	}
	body, err := json.MarshalIndent(overridden, "", "  ")
	if err != nil {
		return gate, err
	}
	body = append(body, '\n')
	if err := os.WriteFile(filepath.Join(control, GateFile), body, 0o600); err != nil {
		return gate, err
	}
	return overridden, nil
}

func protectedPathReason(path string) string {
	clean := filepath.ToSlash(strings.TrimPrefix(path, "./"))
	lower := strings.ToLower(clean)
	switch {
	case strings.HasPrefix(lower, ".github/workflows/"):
		return "modifies workflow file " + clean
	case isAzurePipelinesPath(lower):
		return "modifies pipeline file " + clean
	case lower == ".machinist/merge-policy.md" || lower == "merge_policy.md":
		return "modifies merge policy " + clean
	case isMigrationPath(lower):
		return "modifies migration " + clean
	default:
		return ""
	}
}

func isMigrationPath(lower string) bool {
	if strings.HasPrefix(lower, "migrations/") || strings.Contains(lower, "/migrations/") {
		return true
	}
	if strings.HasSuffix(lower, ".sql") && (strings.HasPrefix(lower, "db/") || strings.Contains(lower, "/db/") || strings.HasPrefix(lower, "schema/") || strings.Contains(lower, "/schema/")) {
		return true
	}
	return false
}

// isAzurePipelinesPath reports whether a lower-cased path is an Azure Pipelines
// definition by its usual names: azure-pipelines.yml (or a variant such as
// azure-pipelines-release.yaml) anywhere, or any file in .azure-pipelines/.
// Azure Pipelines can name a definition anything, so others go unseen.
func isAzurePipelinesPath(lower string) bool {
	if strings.HasPrefix(lower, ".azure-pipelines/") || strings.Contains(lower, "/.azure-pipelines/") {
		return true
	}
	base := filepath.Base(lower)
	return strings.HasPrefix(base, "azure-pipelines") && (strings.HasSuffix(base, ".yml") || strings.HasSuffix(base, ".yaml"))
}

func isTestFile(path string) bool {
	clean := strings.ToLower(filepath.ToSlash(strings.TrimPrefix(path, "./")))
	base := filepath.Base(clean)
	if strings.HasSuffix(base, ".cs") {
		return isDotNetTestPath(clean, filepath.Base(filepath.ToSlash(path)))
	}
	if strings.HasSuffix(base, "_test.go") ||
		strings.Contains(base, ".test.") ||
		strings.Contains(base, ".spec.") ||
		(strings.HasPrefix(base, "test_") && strings.HasSuffix(base, ".py")) ||
		strings.HasSuffix(base, "_test.py") ||
		strings.HasSuffix(base, ".rs") {
		return true
	}
	if strings.HasPrefix(clean, "__tests__/") || strings.Contains(clean, "/__tests__/") {
		switch filepath.Ext(base) {
		case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts":
			return true
		}
	}
	return false
}

// isDotNetTestPath reports whether a C# file is a test: its name ends in
// Test.cs or Tests.cs, matched in its own case so Contest.cs is not one, or a
// folder on its lower-cased path is a test project or folder, such as tests/,
// IntegrationTests/ or Api.Tests/.
func isDotNetTestPath(clean, name string) bool {
	if strings.HasSuffix(name, "Test.cs") || strings.HasSuffix(name, "Tests.cs") ||
		strings.EqualFold(name, "test.cs") || strings.EqualFold(name, "tests.cs") {
		return true
	}
	folders := strings.Split(clean, "/")
	for _, folder := range folders[:len(folders)-1] {
		if folder == "test" || strings.HasSuffix(folder, "tests") || strings.HasSuffix(folder, ".test") {
			return true
		}
	}
	return false
}

func findSkippedTests(patch string) []string {
	var findings []string
	var currentFile string
	add := func(label string) {
		entry := fmt.Sprintf("skips tests in %s (%s)", currentFile, label)
		if currentFile == "" {
			entry = fmt.Sprintf("skips tests (%s)", label)
		}
		if !slices.Contains(findings, entry) {
			findings = append(findings, entry)
		}
	}
	for raw := range strings.Lines(patch) {
		line := strings.TrimRight(raw, "\r\n")
		if after, ok := strings.CutPrefix(line, "+++ b/"); ok {
			currentFile = after
			continue
		}
		if strings.HasPrefix(line, "+++ ") || !strings.HasPrefix(line, "+") {
			continue
		}
		added := line[1:]
		for _, marker := range skippedTestMarkers {
			if containsSkippedMarker(added, marker.needle) {
				add(marker.label)
			}
		}
		if strings.HasSuffix(strings.ToLower(currentFile), ".cs") {
			if xunitSkipAttribute.MatchString(added) {
				add("xUnit Skip")
			}
			if xunitSkipCall.MatchString(added) {
				add("Assert.Skip")
			}
		}
	}
	return findings
}

func containsSkippedMarker(line, needle string) bool {
	if needle == "" {
		return false
	}
	requireLeadingBoundary := isIdentByte(needle[0])
	requireAttrTerminator := needle == "#[ignore"
	offset := 0
	for {
		idx := strings.Index(line[offset:], needle)
		if idx < 0 {
			return false
		}
		pos := offset + idx
		leadingOK := !requireLeadingBoundary || pos == 0 || (!isIdentByte(line[pos-1]) && line[pos-1] != '.')
		trailingOK := true
		if requireAttrTerminator {
			end := pos + len(needle)
			trailingOK = end < len(line) && (line[end] == ']' || line[end] == '=' || line[end] == ' ' || line[end] == '\t')
		}
		if leadingOK && trailingOK {
			return true
		}
		offset = pos + 1
	}
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}
