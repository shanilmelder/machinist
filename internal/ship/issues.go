package ship

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/owainlewis/machinist/internal/protocol"
)

// PlanFile is the plan a planner agent writes and a person approves, in the
// control directory.
const PlanFile = "plan.md"

// maxPlanTasks bounds how many issues one plan files at once: as many as
// Machinist takes from one step.
const maxPlanTasks = protocol.MaxFiledIssues

// maxBatchedPlanTasks bounds a plan filed in batches, each batch at most
// maxPlanTasks: ten rounds of a loop, of 30 tasks each.
const maxBatchedPlanTasks = 300

// Task is one task of a plan: a small pull request's worth of work.
type Task struct {
	Number    int
	Title     string
	Body      string
	BlockedBy []int
	// Team is the label of the team the task is for, from its "Team:"
	// line, or empty: then it is the team's whose job filed the plan.
	Team string
	// Tags are labels for this task's issue only, from its "Tags:" line,
	// next to the template's: a module tag such as mod-shared, or a
	// pipeline:<name> label.
	Tags []string
	// WaitsOn are issues or work items that were there before the plan,
	// such as another plan's, by number, from the task's "Waits on:" line.
	// Machinist starts the task's issue once they are done, as it does for
	// the tasks it is blocked by.
	WaitsOn []int
}

var (
	taskHeading = regexp.MustCompile(`^## (\d+)\.\s+(.+?)\s*$`)
	blockedLine = regexp.MustCompile(`(?i)^blocked by:\s*(.*?)\s*$`)
	teamLine    = regexp.MustCompile(`(?i)^team:\s*(.*?)\s*$`)
	tagsLine    = regexp.MustCompile(`(?i)^tags:\s*(.*?)\s*$`)
	waitsLine   = regexp.MustCompile(`(?i)^waits on:\s*(.*?)\s*$`)
)

// maxTaskTags bounds the tags one task's "Tags:" line gives.
const maxTaskTags = 10

// ParsePlan reads a plan's tasks. Each task is a "## <n>. <title>" heading,
// numbered from 1 in order, then a "Blocked by: none" or "Blocked by: 1, 2"
// line naming earlier tasks, then, if it also waits on issues that were there
// before the plan, a "Waits on: #16674, #16679" line, if the task is for a
// team other than the plan's, a "Team: <label>" line, and, for labels of its
// issue only, a "Tags: a, b" line, in any order, then the task's text.
func ParsePlan(plan string) ([]Task, error) {
	return parsePlan(plan, maxPlanTasks)
}

// parsePlan is ParsePlan for a plan of at most limit tasks.
func parsePlan(plan string, limit int) ([]Task, error) {
	var tasks []Task
	var current *Task
	expectBlocked, expectTeam := false, false
	finish := func() error {
		if current == nil {
			return nil
		}
		if expectBlocked {
			return fmt.Errorf("task %d has no \"Blocked by:\" line under its title", current.Number)
		}
		current.Body = strings.TrimSpace(current.Body)
		if current.Body == "" {
			return fmt.Errorf("task %d says nothing of what to do", current.Number)
		}
		tasks = append(tasks, *current)
		return nil
	}
	for line := range strings.Lines(strings.ReplaceAll(plan, "\r\n", "\n")) {
		line = strings.TrimRight(line, "\n")
		if match := taskHeading.FindStringSubmatch(line); match != nil {
			if err := finish(); err != nil {
				return nil, err
			}
			number, _ := strconv.Atoi(match[1])
			if number != len(tasks)+1 {
				return nil, fmt.Errorf("task %q is numbered %d; number the tasks 1, 2, 3 in order", match[2], number)
			}
			if len(match[2]) > 256 {
				return nil, fmt.Errorf("task %d's title is longer than 256 characters", number)
			}
			current, expectBlocked, expectTeam = &Task{Number: number, Title: match[2]}, true, false
			continue
		}
		if current == nil {
			continue
		}
		if expectBlocked {
			if strings.TrimSpace(line) == "" {
				continue
			}
			match := blockedLine.FindStringSubmatch(strings.TrimSpace(line))
			if match == nil {
				return nil, fmt.Errorf("task %d: the line under its title is %q, not \"Blocked by: none\" or \"Blocked by: 1, 2\"", current.Number, line)
			}
			blockers, err := parseBlockers(current.Number, match[1])
			if err != nil {
				return nil, err
			}
			current.BlockedBy, expectBlocked, expectTeam = blockers, false, true
			continue
		}
		if expectTeam {
			if strings.TrimSpace(line) == "" {
				continue
			}
			if match := teamLine.FindStringSubmatch(strings.TrimSpace(line)); match != nil {
				if match[1] == "" || current.Team != "" {
					return nil, fmt.Errorf("task %d: give it one \"Team:\" line, naming one team", current.Number)
				}
				current.Team = match[1]
				continue
			}
			if match := waitsLine.FindStringSubmatch(strings.TrimSpace(line)); match != nil {
				waits, err := parseWaitsOn(current.Number, match[1])
				if err != nil {
					return nil, err
				}
				if len(current.WaitsOn) > 0 {
					return nil, fmt.Errorf("task %d: give it one \"Waits on:\" line", current.Number)
				}
				current.WaitsOn = waits
				continue
			}
			if match := tagsLine.FindStringSubmatch(strings.TrimSpace(line)); match != nil {
				tags, err := parseTags(current.Number, match[1])
				if err != nil {
					return nil, err
				}
				if len(current.Tags) > 0 {
					return nil, fmt.Errorf("task %d: give it one \"Tags:\" line", current.Number)
				}
				current.Tags = tags
				continue
			}
			expectTeam = false
		}
		current.Body += line + "\n"
	}
	if err := finish(); err != nil {
		return nil, err
	}
	switch {
	case len(tasks) == 0:
		return nil, errors.New("the plan has no tasks; each starts with a heading such as \"## 1. Add the users table\"")
	case len(tasks) > limit && limit == maxBatchedPlanTasks:
		return nil, fmt.Errorf("the plan has %d tasks, more than the %d a plan filed in batches may have", len(tasks), limit)
	case len(tasks) > limit:
		return nil, fmt.Errorf("the plan has %d tasks; file at most %d at once", len(tasks), limit)
	}
	return tasks, nil
}

// parseWaitsOn reads a "Waits on:" line: the numbers of issues or work items
// that were there before the plan, each after a "#", separated by commas.
func parseWaitsOn(task int, text string) ([]int, error) {
	var numbers []int
	for _, field := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' }) {
		digits, ok := strings.CutPrefix(field, "#")
		number, err := strconv.Atoi(digits)
		if !ok || err != nil || number <= 0 || strconv.Itoa(number) != digits {
			return nil, fmt.Errorf("task %d: waits on %q; name an issue or work item by its number, as #16674", task, field)
		}
		if !slices.Contains(numbers, number) {
			numbers = append(numbers, number)
		}
	}
	if len(numbers) == 0 {
		return nil, fmt.Errorf("task %d: its \"Waits on:\" line names no issue", task)
	}
	if len(numbers) > protocol.MaxWaitsOn {
		return nil, fmt.Errorf("task %d waits on %d issues; at most %d", task, len(numbers), protocol.MaxWaitsOn)
	}
	return numbers, nil
}

// parseTags reads a "Tags:" line's labels, separated by commas, each once.
func parseTags(task int, text string) ([]string, error) {
	var tags []string
	for _, tag := range strings.Split(text, ",") {
		tag = strings.TrimSpace(tag)
		switch {
		case tag == "":
			continue
		case len(tag) > 100 || strings.ContainsAny(tag, ";") || strings.ContainsFunc(tag, func(r rune) bool { return r < ' ' }):
			return nil, fmt.Errorf("task %d: tag %q is longer than 100 characters or holds a semicolon or a control character", task, tag)
		case slices.ContainsFunc(tags, func(have string) bool { return strings.EqualFold(have, tag) }):
			continue
		}
		tags = append(tags, tag)
	}
	if len(tags) == 0 {
		return nil, fmt.Errorf("task %d: its \"Tags:\" line names no tag", task)
	}
	if len(tags) > maxTaskTags {
		return nil, fmt.Errorf("task %d has %d tags; give it at most %d", task, len(tags), maxTaskTags)
	}
	var pipelines int
	for _, tag := range tags {
		if strings.HasPrefix(strings.ToLower(tag), "pipeline:") {
			pipelines++
		}
	}
	if pipelines > 1 {
		return nil, fmt.Errorf("task %d: its tags name %d pipelines; name at most one", task, pipelines)
	}
	return tags, nil
}

func parseBlockers(task int, text string) ([]int, error) {
	if strings.EqualFold(text, "none") || text == "" {
		return nil, nil
	}
	var blockers []int
	for _, field := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' }) {
		number, err := strconv.Atoi(strings.TrimPrefix(field, "#"))
		if err != nil {
			return nil, fmt.Errorf("task %d: blocked by %q, which is not a task's number", task, field)
		}
		// A task waits only on tasks before it, so the plan has no cycle.
		if number < 1 || number >= task {
			return nil, fmt.Errorf("task %d: blocked by task %d; a task can wait only on tasks before it", task, number)
		}
		if !slices.Contains(blockers, number) {
			blockers = append(blockers, number)
		}
	}
	return blockers, nil
}

// FileIssuesOptions configures filing a plan's tasks as GitHub issues.
type FileIssuesOptions struct {
	// Control is the control directory, with plan.md and the job's
	// prompt.md.
	Control string
	// Repo is owner/name, where the issues are filed.
	Repo string
	// JobID names the job in each issue it files.
	JobID string
	// Output is the step's $MACHINIST_OUTPUT file. The issues go there as
	// the filed_issues output, so Machinist starts each one once the issues
	// it is blocked by have closed.
	Output string
	// Template, when set, is the issue template each issue is filed from:
	// its title prefix, labels and assignees.
	Template *IssueTemplate
	// Label is the label that has Machinist start a job on an issue, which
	// stays off issues filed from a template that carries it.
	Label string
	// TeamLabel, when set, is the label of the job's team, which every
	// issue filed for no other team gets, so the issues are the team's too.
	TeamLabel string
	// TeamLabels are every team's label, while teams are on. A task whose
	// "Team:" line names one is filed with that label instead.
	TeamLabels []string
	// Batch files only the batch machinist plan-batch chose, after the
	// tasks earlier batches filed, and hands the pipeline the remaining
	// output: how many tasks are left.
	Batch bool
	GH    GH
	Log   io.Writer
}

// filedIssue is a task's issue: one filed now, or one already open with its
// title.
type filedIssue struct {
	Task Task
	// PlanTitle is the task's title in the plan, before an issue
	// template's prefix.
	PlanTitle string
	Number    int
	ID        int64
	URL       string
	Existed   bool
	Linked    bool
	// Earlier is a task an earlier batch filed.
	Earlier bool
}

type githubIssue struct {
	Number      int             `json:"number"`
	ID          int64           `json:"id"`
	Title       string          `json:"title"`
	URL         string          `json:"html_url"`
	PullRequest json.RawMessage `json:"pull_request"`
}

// FileIssues files each task of the approved plan as an issue in the job's
// repository, in the plan's order. A task whose title an open issue already
// has keeps that issue, so filing again files nothing twice. Each issue says
// which issues block it, and links them as GitHub's "blocked by" relation
// where the repository allows. The job's result.md is a checklist of them all,
// which Machinist posts on the issue the job came from, and the filed_issues
// output hands them to Machinist to start in order.
func FileIssues(ctx context.Context, options FileIssuesOptions) error {
	if options.Log == nil {
		options.Log = io.Discard
	}
	if !strings.Contains(options.Repo, "/") {
		return fmt.Errorf("repository %q is not owner/name", options.Repo)
	}
	plan, err := os.ReadFile(filepath.Join(options.Control, PlanFile))
	if err != nil {
		return fmt.Errorf("read the approved plan: %w", err)
	}
	tasks, err := parsePlan(string(plan), planLimit(options.Batch))
	if err != nil {
		return fmt.Errorf("%s: %w", PlanFile, err)
	}
	if err := (PlanTeams{Labels: options.TeamLabels, Default: options.TeamLabel}).resolve(tasks); err != nil {
		return fmt.Errorf("%s: %w", PlanFile, err)
	}
	filed, batch, err := batchOf(options.Control, options.Batch, tasks)
	if err != nil {
		return err
	}
	open, err := openIssues(ctx, options)
	if err != nil {
		return err
	}
	parent := parentIssue(options)

	from := len(filed)
	planTitles := taskTitles(batch)
	if options.Template, err = applyTemplate(options.Template, options.Label, batch, options.Log); err != nil {
		return err
	}
	for at, task := range batch {
		issue := filedIssue{Task: task, PlanTitle: planTitles[at]}
		if existing, ok := open[task.Title]; ok {
			issue.Number, issue.ID, issue.URL, issue.Existed = existing.Number, existing.ID, existing.URL, true
			fmt.Fprintf(options.Log, "Task %d is already #%d: %s\n", task.Number, existing.Number, existing.URL)
		} else {
			created, err := createIssue(ctx, options, taskTemplate(options.Template, task), task, issueBody(task, filed, parent, options.JobID))
			if err != nil {
				return fmt.Errorf("file task %d (%s): %w", task.Number, task.Title, err)
			}
			issue.Number, issue.ID, issue.URL = created.Number, created.ID, created.URL
			fmt.Fprintf(options.Log, "Filed task %d as #%d: %s\n", task.Number, created.Number, created.URL)
		}
		issue.Linked = true
		for _, blocker := range task.BlockedBy {
			if err := linkBlocker(ctx, options, issue.Number, filed[blocker-1].ID); err != nil {
				issue.Linked = false
				fmt.Fprintf(options.Log, "Could not mark #%d as blocked by #%d, so its text says so instead: %v\n", issue.Number, filed[blocker-1].Number, err)
			}
		}
		filed = append(filed, issue)
	}

	if err := writeFiledIssues(options.Output, filed, from); err != nil {
		return err
	}
	if err := writeFiledIssueTeams(options.Output, filed, from); err != nil {
		return err
	}
	if options.Batch {
		if err := finishBatch(options.Control, options.Output, filed, len(tasks)); err != nil {
			return err
		}
	}
	summary := issuesSummary(filed)
	fmt.Fprintln(options.Log)
	fmt.Fprint(options.Log, summary)
	return writeResult(options.Control, summary)
}

// taskTemplate is the template a task's issue is filed from: the template's
// labels, then the task's own tags, then its team's label.
func taskTemplate(template *IssueTemplate, task Task) *IssueTemplate {
	for _, tag := range task.Tags {
		template = withTeamLabel(template, tag)
	}
	return withTeamLabel(template, task.Team)
}

// withTeamLabel adds the team's label to the labels each issue is filed
// with, making a template that only labels when there is none.
func withTeamLabel(template *IssueTemplate, label string) *IssueTemplate {
	label = strings.TrimSpace(label)
	if label == "" {
		return template
	}
	if template == nil {
		return &IssueTemplate{Labels: []string{label}}
	}
	if slices.ContainsFunc(template.Labels, func(have string) bool { return strings.EqualFold(have, label) }) {
		return template
	}
	labelled := *template
	labelled.Labels = append(slices.Clone(template.Labels), label)
	return &labelled
}

// applyTemplate titles each task as the issue template does, and says which
// tasks leave out its sections. It returns the template with the trigger
// label taken off: that label starts a job when the token's owner may start
// jobs, so it would start blocked tasks before what they wait on is done.
func applyTemplate(template *IssueTemplate, label string, tasks []Task, log io.Writer) (*IssueTemplate, error) {
	if template != nil && label != "" && slices.ContainsFunc(template.Labels, func(have string) bool { return strings.EqualFold(have, label) }) {
		kept := *template
		kept.Labels = slices.DeleteFunc(slices.Clone(template.Labels), func(have string) bool { return strings.EqualFold(have, label) })
		fmt.Fprintf(log, "Leaving %s's label %q off: it would start blocked tasks early, and Machinist starts each one itself once what it waits on is done\n", template.Path, label)
		template = &kept
	}
	for index := range tasks {
		tasks[index].Tags = withoutTrigger(tasks[index], label, log)
	}
	if template == nil {
		return nil, nil
	}
	for index := range tasks {
		tasks[index].Title = template.IssueTitle(tasks[index].Title)
		if len(tasks[index].Title) > 256 {
			return nil, fmt.Errorf("task %d's title is longer than 256 characters with the template's %q", tasks[index].Number, template.Title)
		}
		if missing := template.missingSections(tasks[index].Body); len(missing) > 0 {
			fmt.Fprintf(log, "Task %d leaves out the sections %s of %s\n", tasks[index].Number, quoteAll(missing), template.Path)
		}
	}
	return template, nil
}

// withoutTrigger is a task's tags without the label that starts a job,
// which would start it before what it waits on is done.
func withoutTrigger(task Task, label string, log io.Writer) []string {
	if label == "" || !slices.ContainsFunc(task.Tags, func(have string) bool { return strings.EqualFold(have, label) }) {
		return task.Tags
	}
	fmt.Fprintf(log, "Leaving task %d's tag %q off: Machinist starts it itself once what it waits on is done\n", task.Number, label)
	return slices.DeleteFunc(slices.Clone(task.Tags), func(have string) bool { return strings.EqualFold(have, label) })
}

// taskTitles are the tasks' titles, in order.
func taskTitles(tasks []Task) []string {
	titles := make([]string, len(tasks))
	for index, task := range tasks {
		titles[index] = task.Title
	}
	return titles
}

// writeFiledIssues adds the filed_issues output to the step's output file:
// the issues filed from the task at index from on, each with the issues it
// is blocked by, which may be earlier batches'. Two tasks that kept the same
// open issue are one issue.
func writeFiledIssues(output string, filed []filedIssue, from int) error {
	if output == "" {
		return nil
	}
	var issues []protocol.FiledIssue
	index := map[int]int{}
	for _, issue := range filed[from:] {
		at, seen := index[issue.Number]
		if !seen {
			at = len(issues)
			index[issue.Number] = at
			issues = append(issues, protocol.FiledIssue{Number: issue.Number})
		}
		for _, number := range blockerNumbers(issue.Task, filed) {
			if number != issue.Number && !slices.Contains(issues[at].BlockedBy, number) {
				issues[at].BlockedBy = append(issues[at].BlockedBy, number)
			}
		}
	}
	file, err := os.OpenFile(output, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("hand the issues to Machinist: %w", err)
	}
	outputs := protocol.FiledIssuesOutputs(issues)
	for _, name := range slices.Sorted(maps.Keys(outputs)) {
		if _, err = fmt.Fprintf(file, "%s=%s\n", name, outputs[name]); err != nil {
			break
		}
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("hand the issues to Machinist: %w", err)
	}
	return nil
}

// writeFiledIssueTeams adds the filed_issue_teams output to the step's output
// file: the team each issue filed from the task at index from on is for, so
// Machinist starts it for that team. An issue of no team is left out.
func writeFiledIssueTeams(output string, filed []filedIssue, from int) error {
	teams := map[int]string{}
	for _, issue := range filed[from:] {
		if issue.Task.Team != "" {
			if _, seen := teams[issue.Number]; !seen {
				teams[issue.Number] = issue.Task.Team
			}
		}
	}
	outputs := protocol.FiledIssueTeamsOutputs(teams)
	for _, name := range slices.Sorted(maps.Keys(outputs)) {
		if err := appendOutput(output, name, outputs[name]); err != nil {
			return err
		}
	}
	return nil
}

// openIssues are the repository's open issues, by title.
func openIssues(ctx context.Context, options FileIssuesOptions) (map[string]githubIssue, error) {
	stdout, stderr, err := options.GH(ctx, "api", "--paginate", "--jq", ".[]", fmt.Sprintf("repos/%s/issues?state=open&per_page=100", options.Repo))
	if err != nil {
		return nil, fmt.Errorf("list the open issues of %s: %s", options.Repo, ghError(stderr, err))
	}
	issues := map[string]githubIssue{}
	decoder := json.NewDecoder(strings.NewReader(string(stdout)))
	for decoder.More() {
		var issue githubIssue
		if err := decoder.Decode(&issue); err != nil {
			return nil, fmt.Errorf("read the open issues of %s: %w", options.Repo, err)
		}
		if len(issue.PullRequest) > 0 && string(issue.PullRequest) != "null" {
			continue
		}
		if _, seen := issues[issue.Title]; !seen {
			issues[issue.Title] = issue
		}
	}
	return issues, nil
}

func createIssue(ctx context.Context, options FileIssuesOptions, template *IssueTemplate, task Task, body string) (githubIssue, error) {
	args := []string{"api", "--method", "POST", fmt.Sprintf("repos/%s/issues", options.Repo), "-f", "title=" + task.Title, "-f", "body=" + body}
	if template != nil {
		for _, label := range template.Labels {
			args = append(args, "-f", "labels[]="+label)
		}
		for _, assignee := range template.Assignees {
			args = append(args, "-f", "assignees[]="+assignee)
		}
	}
	stdout, stderr, err := options.GH(ctx, args...)
	if err != nil {
		return githubIssue{}, errors.New(ghError(stderr, err))
	}
	var created githubIssue
	if err := json.Unmarshal(stdout, &created); err != nil || created.Number == 0 {
		return githubIssue{}, fmt.Errorf("GitHub answered with no issue: %s", strings.TrimSpace(string(stdout)))
	}
	return created, nil
}

// blockerNumbers are the issues a task's issue waits on: those of the tasks
// it is blocked by, then those it waits on that were there before the plan.
func blockerNumbers(task Task, filed []filedIssue) []int {
	var numbers []int
	for _, blocker := range task.BlockedBy {
		numbers = append(numbers, filed[blocker-1].Number)
	}
	for _, number := range task.WaitsOn {
		if !slices.Contains(numbers, number) {
			numbers = append(numbers, number)
		}
	}
	return numbers
}

// hashed writes issue numbers as "#12".
func hashed(numbers []int) []string {
	parts := make([]string, len(numbers))
	for i, number := range numbers {
		parts[i] = fmt.Sprintf("#%d", number)
	}
	return parts
}

func linkBlocker(ctx context.Context, options FileIssuesOptions, issue int, blockerID int64) error {
	_, stderr, err := options.GH(ctx, "api", "--method", "POST", fmt.Sprintf("repos/%s/issues/%d/dependencies/blocked_by", options.Repo, issue), "-F", fmt.Sprintf("issue_id=%d", blockerID))
	// Filing again links what is already linked.
	if err != nil && !strings.Contains(stderr, "already") {
		return errors.New(ghError(stderr, err))
	}
	return nil
}

func ghError(stderr string, err error) string {
	if message := strings.TrimSpace(stderr); message != "" {
		return message
	}
	return err.Error()
}

// issueBody is a task's issue: its text, what blocks it, and where it came
// from.
func issueBody(task Task, filed []filedIssue, parent int, jobID string) string {
	var body strings.Builder
	body.WriteString(task.Body)
	if blockers := hashed(blockerNumbers(task, filed)); len(blockers) > 0 {
		fmt.Fprintf(&body, "\n\nBlocked by %s. Machinist starts this once %s closed.", strings.Join(blockers, ", "), plural(len(blockers), "it has", "they have"))
	}
	if parent != 0 {
		fmt.Fprintf(&body, "\n\nPart of #%d.", parent)
	}
	if jobID != "" {
		fmt.Fprintf(&body, "\n\n<sub>Filed by Machinist from a plan approved in job %s.</sub>", jobID)
	}
	return body.String()
}

// issuesSummary is the checklist of a plan's issues, in order.
func issuesSummary(filed []filedIssue) string {
	var summary strings.Builder
	summary.WriteString("## Plan filed as issues\n\n")
	var ready []string
	for _, issue := range filed {
		fmt.Fprintf(&summary, "- [ ] #%d %s", issue.Number, issue.Task.Title)
		var notes []string
		if blockers := hashed(blockerNumbers(issue.Task, filed)); len(blockers) > 0 {
			notes = append(notes, "blocked by "+strings.Join(blockers, ", "))
		} else if !issue.Earlier {
			ready = append(ready, fmt.Sprintf("#%d", issue.Number))
		}
		if issue.Existed {
			notes = append(notes, "already open")
		}
		if len(notes) > 0 {
			fmt.Fprintf(&summary, " (%s)", strings.Join(notes, "; "))
		}
		summary.WriteString("\n")
	}
	summary.WriteString("\n")
	summary.WriteString(startsNow(ready, "each blocked issue once the issues it waits on have closed"))
	summary.WriteString(" This needs Machinist to watch this repository's GitHub issues; if it does not, hand each issue to Machinist when it is ready.\n")
	return summary.String()
}

// startsNow says which of the issues just filed Machinist starts at once,
// and when it starts the rest.
func startsNow(ready []string, rest string) string {
	if len(ready) == 0 {
		return "Machinist starts " + rest + "."
	}
	return fmt.Sprintf("Machinist starts %s now, and %s.", strings.Join(ready, ", "), rest)
}

func quoteAll(items []string) string {
	quoted := make([]string, len(items))
	for index, item := range items {
		quoted[index] = strconv.Quote(item)
	}
	return strings.Join(quoted, ", ")
}

func plural(count int, one, many string) string {
	if count == 1 {
		return one
	}
	return many
}

// parentIssue is the issue in the job's repository that the job's prompt
// links, which is the issue the job came from, or 0.
func parentIssue(options FileIssuesOptions) int {
	prompt, err := os.ReadFile(filepath.Join(options.Control, "prompt.md"))
	if err != nil {
		return 0
	}
	link := regexp.MustCompile(`https://github\.com/` + regexp.QuoteMeta(options.Repo) + `/issues/(\d+)\b`)
	match := link.FindStringSubmatch(string(prompt))
	if match == nil {
		return 0
	}
	number, _ := strconv.Atoi(match[1])
	return number
}
