package tickets

import (
	"fmt"
	"strings"
)

// A job is a feature or a bug fix. Its kind names the branch it works on.
const (
	KindFeature = "feature"
	KindBug     = "bug"
)

// legacyBranchPrefix is the branch prefix of jobs from before jobs had a
// kind. Their branches keep it, so their pull requests are still found.
const legacyBranchPrefix = "machinist/"

// maxBranchSlug is the longest the title part of a branch name gets.
const maxBranchSlug = 48

// NormalizeKind reads a job's kind. Empty means a feature.
func NormalizeKind(kind string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "", KindFeature:
		return KindFeature, nil
	case KindBug, "bug-fix", "bugfix", "fix":
		return KindBug, nil
	default:
		return "", fmt.Errorf("kind %q is not feature or bug", kind)
	}
}

// KindFromLabels is bug when an issue carries a bug label (bug, bugfix,
// bug-fix, or type:bug and kind:bug), and feature otherwise.
func KindFromLabels(labels []string) string {
	for _, label := range labels {
		name := strings.ToLower(strings.TrimSpace(label))
		for _, prefix := range []string{"type:", "kind:"} {
			if rest, ok := strings.CutPrefix(name, prefix); ok {
				name = strings.TrimSpace(rest)
			}
		}
		switch name {
		case "bug", "bugfix", "bug-fix":
			return KindBug
		}
	}
	return KindFeature
}

// BranchFor names the branch a new job works on: feature/<title>-<id> or
// bug-fix/<title>-<id>, where <id> is the start of the job's ID, so two jobs
// with the same title never share a branch. A job from a tracker issue puts
// the issue's ID in front, as in feature/eng-42-<title>-<id> for Linear's
// ENG-42 or feature/123-<title>-<id> for GitHub issue 123, so the branch and
// its pull request lead back to the issue.
func BranchFor(kind, title, id, issueRef string) string {
	prefix := "feature/"
	if kind == KindBug {
		prefix = "bug-fix/"
	}
	short := strings.TrimPrefix(id, "t_")
	if len(short) > 6 {
		short = short[:6]
	}
	parts := make([]string, 0, 3)
	for _, part := range []string{branchSlug(issueRef), branchSlug(title), short} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return prefix + strings.Join(parts, "-")
}

// branchSlug is a title in lower case letters, digits and single dashes, cut
// at a word to at most maxBranchSlug characters.
func branchSlug(title string) string {
	var slug strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if dash && slug.Len() > 0 {
				slug.WriteByte('-')
			}
			slug.WriteRune(r)
			dash = false
			continue
		}
		dash = true
	}
	out := slug.String()
	if len(out) <= maxBranchSlug {
		return out
	}
	out = out[:maxBranchSlug]
	if cut := strings.LastIndexByte(out, '-'); cut > maxBranchSlug/2 {
		out = out[:cut]
	}
	return strings.TrimRight(out, "-")
}
