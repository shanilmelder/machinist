package ship

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/owainlewis/machinist/internal/azdo"
	"github.com/owainlewis/machinist/internal/forge"
)

// planWorkItemTypes are the work item types a plan's tasks are filed as, in
// order of preference: each process's type for a piece of product work.
// Agile has User Story, Scrum Product Backlog Item, CMMI Requirement and
// Basic Issue. Agile's own Issue is an impediment, so it comes last.
var planWorkItemTypes = []string{"User Story", "Product Backlog Item", "Requirement", "Issue"}

// FileWorkItemsOptions configures filing a plan's tasks as Azure Boards work
// items.
type FileWorkItemsOptions struct {
	// Control is the control directory, with plan.md and the job's
	// prompt.md.
	Control string
	// Repo is the job's Azure DevOps repository. The work items are filed in
	// its project.
	Repo   forge.Repo
	Client *azdo.Client
	// JobID names the job in each work item it files.
	JobID string
	// Output is the step's $MACHINIST_OUTPUT file, where the work items go as
	// the filed_issues output.
	Output string
	// Template, when set, is the issue template each task follows: its title
	// prefix, and its labels as tags. Work items get no assignees from it.
	Template *IssueTemplate
	// Label is the tag that hands a work item to Machinist, which stays off
	// the work items.
	Label string
	// TeamLabel, when set, is the tag of the job's team, which every work
	// item filed for no other team gets, so the work items are the team's
	// too.
	TeamLabel string
	// TeamLabels are every team's label, while teams are on. A task whose
	// "Team:" line names one is tagged with that label instead.
	TeamLabels []string
	// Type is the work item type to file. Empty picks the project process's
	// type for product work.
	Type string
	// Batch files only the batch machinist plan-batch chose, as
	// FileIssuesOptions.Batch does.
	Batch bool
	Log   io.Writer
}

// FileWorkItems files each task of the approved plan as a work item in the
// project of the job's Azure DevOps repository, in the plan's order. A task
// whose title an open work item of that type already has keeps it, so filing
// again files nothing twice. A task links the work items it waits on as its
// predecessors, and the work item the job came from, if any, as its parent.
// result.md is a checklist of them all, and the filed_issues output hands
// them to Machinist to start in order.
func FileWorkItems(ctx context.Context, options FileWorkItemsOptions) error {
	if options.Log == nil {
		options.Log = io.Discard
	}
	if options.Repo.Provider != forge.AzureDevOps || options.Client == nil {
		return fmt.Errorf("%s is not an Azure DevOps repository", options.Repo)
	}
	organization, project := options.Repo.Owner, options.Repo.Project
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
	from := len(filed)
	planTitles := taskTitles(batch)
	if options.Template, err = applyTemplate(options.Template, options.Label, batch, options.Log); err != nil {
		return err
	}
	if options.Template != nil && len(options.Template.Assignees) > 0 {
		fmt.Fprintf(options.Log, "Leaving %s's assignees off: assign the work items in Azure Boards\n", options.Template.Path)
	}
	workItemType, err := planWorkItemType(ctx, options.Client, organization, project, options.Type)
	if err != nil {
		return err
	}
	open, err := openWorkItems(ctx, options.Client, organization, project, workItemType, batch)
	if err != nil {
		return err
	}
	parent := parentWorkItem(options.Control, organization)

	for at, task := range batch {
		issue := filedIssue{Task: task, PlanTitle: planTitles[at]}
		if existing, ok := open[task.Title]; ok {
			issue.Number, issue.URL, issue.Existed = existing.ID, azdo.WorkItemURL(organization, project, existing.ID), true
			fmt.Fprintf(options.Log, "Task %d is already %s %d: %s\n", task.Number, workItemType, existing.ID, issue.URL)
			if err := linkWorkItem(ctx, options.Client, organization, existing, task, filed, parent); err != nil {
				fmt.Fprintf(options.Log, "Could not link %s %d to the work items it waits on, so its text says so instead: %v\n", workItemType, existing.ID, err)
			}
		} else {
			created, err := createWorkItem(ctx, options, workItemType, task, filed, parent)
			if err != nil {
				return fmt.Errorf("file task %d (%s): %w", task.Number, task.Title, err)
			}
			issue.Number, issue.URL = created.ID, azdo.WorkItemURL(organization, project, created.ID)
			fmt.Fprintf(options.Log, "Filed task %d as %s %d: %s\n", task.Number, workItemType, created.ID, issue.URL)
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
	summary := workItemsSummary(filed, workItemType)
	fmt.Fprintln(options.Log)
	fmt.Fprint(options.Log, summary)
	return writeResult(options.Control, summary)
}

// planWorkItemType is the type the plan's work items are filed as: the one
// asked for, which the project must have, or else the process's type for
// product work.
func planWorkItemType(ctx context.Context, client *azdo.Client, organization, project, asked string) (string, error) {
	types, err := client.WorkItemTypes(ctx, organization, project)
	if err != nil {
		return "", fmt.Errorf("read the work item types of %s: %w", project, err)
	}
	if asked = strings.TrimSpace(asked); asked != "" {
		if at := slices.IndexFunc(types, func(name string) bool { return strings.EqualFold(name, asked) }); at >= 0 {
			return types[at], nil
		}
		return "", fmt.Errorf("project %s has no work item type %q; it has %s", project, asked, strings.Join(types, ", "))
	}
	for _, preferred := range planWorkItemTypes {
		if at := slices.IndexFunc(types, func(name string) bool { return strings.EqualFold(name, preferred) }); at >= 0 {
			return types[at], nil
		}
	}
	return "", fmt.Errorf("project %s has none of the work item types %s; name one with --type", project, strings.Join(planWorkItemTypes, ", "))
}

// openWorkItems are the project's work items of the type, still to be done,
// that have a task's title, by title.
func openWorkItems(ctx context.Context, client *azdo.Client, organization, project, workItemType string, tasks []Task) (map[string]azdo.WorkItem, error) {
	titles := make([]string, len(tasks))
	for index, task := range tasks {
		titles[index] = azdo.QuoteWIQL(task.Title)
	}
	query := "SELECT [System.Id] FROM WorkItems WHERE [System.TeamProject] = " + azdo.QuoteWIQL(project) +
		" AND [System.WorkItemType] = " + azdo.QuoteWIQL(workItemType) +
		" AND [System.Title] IN (" + strings.Join(titles, ", ") + ") ORDER BY [System.Id]"
	ids, err := client.QueryWorkItems(ctx, organization, project, query, 200)
	if err != nil {
		return nil, fmt.Errorf("find the open work items of %s: %w", project, err)
	}
	open := map[string]azdo.WorkItem{}
	if len(ids) == 0 {
		return open, nil
	}
	items, err := client.WorkItems(ctx, organization, ids)
	if err != nil {
		return nil, fmt.Errorf("read the open work items of %s: %w", project, err)
	}
	states, err := client.States(ctx, organization, project, workItemType)
	if err != nil {
		return nil, fmt.Errorf("read the states of %s: %w", workItemType, err)
	}
	done := map[string]bool{}
	for _, state := range states {
		switch state.Category {
		case azdo.CategoryResolved, azdo.CategoryCompleted, azdo.CategoryRemoved:
			done[strings.ToLower(state.Name)] = true
		}
	}
	for _, item := range items {
		if done[strings.ToLower(item.Fields.State)] {
			continue
		}
		if _, seen := open[item.Fields.Title]; !seen {
			open[item.Fields.Title] = item
		}
	}
	return open, nil
}

// createWorkItem files one task, linked to the work items it waits on and to
// the work item the job came from. Its text is Markdown where the
// organization takes it, and else HTML.
func createWorkItem(ctx context.Context, options FileWorkItemsOptions, workItemType string, task Task, filed []filedIssue, parent int) (azdo.WorkItem, error) {
	organization, project := options.Repo.Owner, options.Repo.Project
	text := workItemText(task, filed, parent, options.JobID)
	fields := func(description azdo.PatchOperation, format bool) azdo.JSONPatch {
		patch := azdo.JSONPatch{
			{Op: "add", Path: "/fields/System.Title", Value: task.Title},
			description,
		}
		if format {
			patch = append(patch, azdo.PatchOperation{Op: "add", Path: "/multilineFieldsFormat/System.Description", Value: "Markdown"})
		}
		if template := withTeamLabel(options.Template, task.Team); template != nil && len(template.Labels) > 0 {
			patch = append(patch, azdo.PatchOperation{Op: "add", Path: "/fields/System.Tags", Value: azdo.JoinTags(template.Labels)})
		}
		for _, blocker := range task.BlockedBy {
			patch = append(patch, options.Client.AddRelation(organization, azdo.LinkPredecessor, filed[blocker-1].Number))
		}
		if parent != 0 {
			patch = append(patch, options.Client.AddRelation(organization, azdo.LinkParent, parent))
		}
		return patch
	}
	created, err := options.Client.CreateWorkItem(ctx, organization, project, workItemType,
		fields(azdo.PatchOperation{Op: "add", Path: "/fields/System.Description", Value: text}, true))
	var failure *azdo.Error
	if errors.As(err, &failure) && failure.Status == 400 && strings.Contains(strings.ToLower(failure.Message), "multilinefieldsformat") {
		// An organization that keeps every description in HTML.
		created, err = options.Client.CreateWorkItem(ctx, organization, project, workItemType,
			fields(azdo.PatchOperation{Op: "add", Path: "/fields/System.Description", Value: plainHTML(text)}, false))
	}
	return created, err
}

// linkWorkItem links a work item that was already open to the work items its
// task waits on and to the job's work item. A link it already has is kept.
func linkWorkItem(ctx context.Context, client *azdo.Client, organization string, item azdo.WorkItem, task Task, filed []filedIssue, parent int) error {
	var failures []error
	link := func(kind string, id int) {
		if id == 0 || id == item.ID {
			return
		}
		updated, err := client.UpdateWorkItem(ctx, organization, item.ID, item.Rev, azdo.JSONPatch{client.AddRelation(organization, kind, id)})
		var failure *azdo.Error
		switch {
		case err == nil:
			item.Rev = updated.Rev
		case errors.As(err, &failure) && failure.Status == 400 && strings.Contains(strings.ToLower(failure.Message), "already exists"):
		default:
			failures = append(failures, err)
		}
	}
	for _, blocker := range task.BlockedBy {
		link(azdo.LinkPredecessor, filed[blocker-1].Number)
	}
	link(azdo.LinkParent, parent)
	return errors.Join(failures...)
}

// workItemText is a task's work item text, in Markdown: its text, what it
// waits on, and where it came from.
func workItemText(task Task, filed []filedIssue, parent int, jobID string) string {
	var body strings.Builder
	body.WriteString(task.Body)
	if len(task.BlockedBy) > 0 {
		var blockers []string
		for _, blocker := range task.BlockedBy {
			blockers = append(blockers, fmt.Sprintf("#%d", filed[blocker-1].Number))
		}
		fmt.Fprintf(&body, "\n\nWaits on %s. Machinist starts this once %s done.", strings.Join(blockers, ", "), plural(len(blockers), "it is", "they are"))
	}
	if parent != 0 {
		fmt.Fprintf(&body, "\n\nPart of #%d.", parent)
	}
	if jobID != "" {
		fmt.Fprintf(&body, "\n\n<sub>Filed by Machinist from a plan approved in job %s.</sub>", jobID)
	}
	return body.String()
}

// plainHTML keeps Markdown's text readable in an HTML field: escaped, with
// its paragraphs and line breaks.
func plainHTML(text string) string {
	var paragraphs []string
	for _, paragraph := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n\n") {
		if paragraph = strings.TrimSpace(paragraph); paragraph != "" {
			paragraphs = append(paragraphs, "<p>"+strings.ReplaceAll(html.EscapeString(paragraph), "\n", "<br>")+"</p>")
		}
	}
	return strings.Join(paragraphs, "")
}

// workItemsSummary is the checklist of a plan's work items, in order.
func workItemsSummary(filed []filedIssue, workItemType string) string {
	var summary strings.Builder
	summary.WriteString("## Plan filed as work items\n\n")
	var ready []string
	for _, issue := range filed {
		fmt.Fprintf(&summary, "- [ ] [%s %d](%s) %s", workItemType, issue.Number, issue.URL, issue.Task.Title)
		var notes []string
		if len(issue.Task.BlockedBy) > 0 {
			var blockers []string
			for _, blocker := range issue.Task.BlockedBy {
				blockers = append(blockers, strconv.Itoa(filed[blocker-1].Number))
			}
			notes = append(notes, "waits on "+strings.Join(blockers, ", "))
		} else if !issue.Earlier {
			ready = append(ready, strconv.Itoa(issue.Number))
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
	summary.WriteString(startsNow(ready, "each one that waits once the work items before it are done"))
	summary.WriteString(" This needs Machinist to watch this project on Azure Boards (azure_devops.boards); if it does not, tag each work item for Machinist when it is ready.\n")
	return summary.String()
}

// parentWorkItem is the work item of the organization that the job's prompt
// links, which is the work item the job came from, or 0.
func parentWorkItem(control, organization string) int {
	prompt, err := os.ReadFile(filepath.Join(control, "prompt.md"))
	if err != nil {
		return 0
	}
	link := regexp.MustCompile(`(?i)https://dev\.azure\.com/` + regexp.QuoteMeta(organization) + `/[^/\s]+/_workitems/edit/(\d+)\b`)
	match := link.FindStringSubmatch(string(prompt))
	if match == nil {
		return 0
	}
	number, _ := strconv.Atoi(match[1])
	return number
}
