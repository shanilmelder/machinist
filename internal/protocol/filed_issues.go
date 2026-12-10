package protocol

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// FiledIssuesOutput is the step output in which `machinist file-issues` lists
// the GitHub issues it filed from an approved plan, with the issues each one
// waits on. Machinist starts each issue once those are closed.
const FiledIssuesOutput = "filed_issues"

// MaxFiledIssues caps the issues one plan may hand to Machinist.
const MaxFiledIssues = 20

// FiledIssue is one issue a plan filed, and the issues of the same plan that
// must close before it starts.
type FiledIssue struct {
	Number    int
	BlockedBy []int
}

// FormatFiledIssues writes issues as the filed_issues output: entries
// separated by spaces, each an issue number followed, if it waits on others,
// by "<" and their numbers separated by commas, such as "1 2<1 3<1,2".
func FormatFiledIssues(issues []FiledIssue) string {
	entries := make([]string, len(issues))
	for i, issue := range issues {
		entry := strconv.Itoa(issue.Number)
		if len(issue.BlockedBy) > 0 {
			blockers := make([]string, len(issue.BlockedBy))
			for j, number := range issue.BlockedBy {
				blockers[j] = strconv.Itoa(number)
			}
			entry += "<" + strings.Join(blockers, ",")
		}
		entries[i] = entry
	}
	return strings.Join(entries, " ")
}

// ParseFiledIssues reads a filed_issues output. Every issue an entry waits on
// must be an entry of its own, so a plan only waits on issues it filed.
func ParseFiledIssues(value string) ([]FiledIssue, error) {
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return nil, fmt.Errorf("lists no issues")
	}
	if len(fields) > MaxFiledIssues {
		return nil, fmt.Errorf("lists %d issues; at most %d", len(fields), MaxFiledIssues)
	}
	issues := make([]FiledIssue, 0, len(fields))
	seen := map[int]bool{}
	for _, field := range fields {
		head, tail, waits := strings.Cut(field, "<")
		number, err := issueNumber(head)
		if err != nil {
			return nil, fmt.Errorf("entry %q: %w", field, err)
		}
		if seen[number] {
			return nil, fmt.Errorf("lists #%d twice", number)
		}
		seen[number] = true
		issue := FiledIssue{Number: number}
		if waits {
			for _, part := range strings.Split(tail, ",") {
				blocker, err := issueNumber(part)
				if err != nil {
					return nil, fmt.Errorf("entry %q: %w", field, err)
				}
				if blocker == number {
					return nil, fmt.Errorf("#%d waits on itself", number)
				}
				if !slices.Contains(issue.BlockedBy, blocker) {
					issue.BlockedBy = append(issue.BlockedBy, blocker)
				}
			}
		}
		issues = append(issues, issue)
	}
	for _, issue := range issues {
		for _, blocker := range issue.BlockedBy {
			if !seen[blocker] {
				return nil, fmt.Errorf("#%d waits on #%d, which it does not list", issue.Number, blocker)
			}
		}
	}
	return issues, nil
}

func issueNumber(text string) (int, error) {
	number, err := strconv.Atoi(text)
	if err != nil || number <= 0 || strconv.Itoa(number) != text {
		return 0, fmt.Errorf("%q is not an issue number", text)
	}
	return number, nil
}
