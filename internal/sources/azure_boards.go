package sources

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/owainlewis/machinist/internal/azdo"
	"github.com/owainlewis/machinist/internal/tickets"
)

const (
	// AzureBoardsName is the Azure Boards tracker's ticket source.
	AzureBoardsName = "azure-boards"
	// DefaultAzureBoardsTag is the tag that hands a work item to Machinist.
	DefaultAzureBoardsTag = "machinist"

	// maxBoardsItems bounds how many work items one read returns.
	maxBoardsItems = 200
	// maxBoardsCommentPages bounds one work item's comments in one read.
	maxBoardsCommentPages = 5

	// boardsSignature ends every comment Machinist posts, so its own comments
	// are never read as a person's reply, even when Machinist signs in as
	// that person with their personal access token.
	boardsSignature = "Posted by Machinist"
	boardsStart     = "Machinist started a job for this work item. It will comment here with the pull request, or with what it found if no change is needed."
	boardsFinish    = "Machinist's pull request was merged."
)

// AzureBoards takes work from Azure Boards: a work item tagged Tag, in one of
// Projects, by an allowed person, starts a job. Machinist moves the work item
// along its process's states as the job goes: to the first In Progress state
// when it starts, back to the first Proposed state when it returns, and to
// the first Completed state when the pull request merges. As it starts a
// work item no one is assigned, it assigns the job's owner, so the process
// does not assign the person whose token Machinist uses. It implements
// Tracker.
type AzureBoards struct {
	Client       *azdo.Client
	Organization string
	// Projects are the projects to watch.
	Projects []string
	// Routes pick each work item's repository.
	Routes BoardsRoutes
	// Tag hands a work item to Machinist. Defaults to "machinist".
	Tag string
	// InProgressTag, when set, is on a work item while its job runs.
	InProgressTag string
	// Source names the tracker, its jobs' source and what it keeps; empty is
	// AzureBoardsName. Each organization's Boards needs its own: see
	// AzureBoardsSource.
	Source string
	// People finds the Azure DevOps account each member linked, to assign
	// them their jobs' work items. Without it, Machinist assigns no one.
	People BoardsPeople

	mu     sync.Mutex
	states map[string][]azdo.WorkItemState
}

var (
	_ Tracker    = (*AzureBoards)(nil)
	_ Reassigner = (*AzureBoards)(nil)
)

// BoardsPeople are Machinist's members, as Azure Boards knows them.
type BoardsPeople interface {
	// LinkedAzureDevOps is the Azure DevOps account a member linked for an
	// organization, or tickets.ErrNotFound.
	LinkedAzureDevOps(ctx context.Context, userID, organization string) (tickets.LinkedAccount, error)
}

// BoardsRoutes map work items to repositories: by area path, the deepest
// listed one that holds the work item, and else by project.
type BoardsRoutes struct {
	Projects  map[string]string
	AreaPaths map[string]string
}

// Route returns the repository for a work item, and the area path that chose
// it, if one did.
func (r BoardsRoutes) Route(project, areaPath string) (repository, area string) {
	best := -1
	for listed, repo := range r.AreaPaths {
		if !underArea(areaPath, listed) {
			continue
		}
		if depth := strings.Count(listed, `\`); depth > best {
			best, repository, area = depth, repo, listed
		}
	}
	if best >= 0 {
		return repository, area
	}
	for listed, repo := range r.Projects {
		if strings.EqualFold(listed, project) {
			return repo, ""
		}
	}
	return "", ""
}

// underArea reports whether path is area or one of its children.
func underArea(path, area string) bool {
	path, area = strings.ToLower(strings.Trim(path, `\`)), strings.ToLower(strings.Trim(area, `\`))
	return path == area || strings.HasPrefix(path, area+`\`)
}

// Repositories are every repository a route names.
func (r BoardsRoutes) Repositories() []string {
	var repositories []string
	for _, routes := range []map[string]string{r.Projects, r.AreaPaths} {
		for _, repo := range routes {
			if !containsFold(repositories, repo) {
				repositories = append(repositories, repo)
			}
		}
	}
	sort.Strings(repositories)
	return repositories
}

func containsFold(list []string, value string) bool {
	for _, item := range list {
		if strings.EqualFold(item, value) {
			return true
		}
	}
	return false
}

func (b *AzureBoards) Name() string {
	if b.Source != "" {
		return b.Source
	}
	return AzureBoardsName
}

// AzureBoardsSource names the Boards of an organization other than
// azure_devops.organization, whose Boards is AzureBoardsName, so the same work
// item number in two organizations is two work items.
func AzureBoardsSource(organization string) string { return AzureBoardsName + ":" + organization }

// IsAzureBoards reports whether a ticket source is an organization's Azure
// Boards.
func IsAzureBoards(source string) bool {
	return source == AzureBoardsName || strings.HasPrefix(source, AzureBoardsName+":")
}

func (b *AzureBoards) tag() string {
	if tag := strings.TrimSpace(b.Tag); tag != "" {
		return tag
	}
	return DefaultAzureBoardsTag
}

// boardsIssue is how Machinist names a work item: project/id.
func boardsIssue(project string, id int) string { return project + "/" + strconv.Itoa(id) }

func parseBoardsIssue(issue string) (string, int, error) {
	cut := strings.LastIndex(issue, "/")
	if cut <= 0 {
		return "", 0, fmt.Errorf("azure boards: %q is not project/id", issue)
	}
	id, err := strconv.Atoi(issue[cut+1:])
	if err != nil || id <= 0 {
		return "", 0, fmt.Errorf("azure boards: %q is not project/id", issue)
	}
	return issue[:cut], id, nil
}

// taggedQuery finds the work items carrying the tag in a project, changed
// after since unless since is zero, least recently changed first.
func (b *AzureBoards) taggedQuery(project string, since time.Time) string {
	query := "SELECT [System.Id] FROM WorkItems WHERE [System.TeamProject] = " + azdo.QuoteWIQL(project) +
		" AND [System.Tags] CONTAINS " + azdo.QuoteWIQL(b.tag())
	if !since.IsZero() {
		query += " AND [System.ChangedDate] > " + azdo.WIQLTime(since)
	}
	return query + " ORDER BY [System.ChangedDate] ASC"
}

// tagged reads the open work items carrying the tag, in every project.
func (b *AzureBoards) tagged(ctx context.Context, since time.Time) ([]azdo.WorkItem, error) {
	var items []azdo.WorkItem
	for _, project := range b.Projects {
		ids, err := b.Client.QueryWorkItems(ctx, b.Organization, project, b.taggedQuery(project, since), maxBoardsItems)
		if err != nil {
			return nil, err
		}
		found, err := b.Client.WorkItems(ctx, b.Organization, ids)
		if err != nil {
			return nil, err
		}
		for _, item := range found {
			if !azdo.HasTag(item.Fields.TagList(), b.tag()) {
				continue
			}
			category, err := b.category(ctx, item)
			if err != nil {
				return nil, err
			}
			if isOpenCategory(category) {
				items = append(items, item)
			}
		}
	}
	return items, nil
}

// isOpenCategory reports whether a work item in a state of this category is
// still to be done.
func isOpenCategory(category string) bool {
	return category != azdo.CategoryResolved && category != azdo.CategoryCompleted && category != azdo.CategoryRemoved
}

// Assignments lists the open work items tagged for Machinist and changed
// after since, oldest first, each with who tagged it.
func (b *AzureBoards) Assignments(ctx context.Context, since time.Time) ([]Assignment, error) {
	items, err := b.tagged(ctx, since)
	if err != nil {
		return nil, err
	}
	assignments := make([]Assignment, 0, len(items))
	for _, item := range items {
		if !item.Fields.ChangedDate.After(since) {
			continue
		}
		actor, givenAt, err := b.tagger(ctx, item.ID)
		if err != nil {
			return nil, err
		}
		assignment := b.assignment(item)
		assignment.Actor = actor
		assignment.GivenAt = givenAt
		assignments = append(assignments, assignment)
	}
	sort.SliceStable(assignments, func(i, j int) bool { return assignments[i].UpdatedAt.Before(assignments[j].UpdatedAt) })
	return assignments, nil
}

// assignment is a work item as Machinist starts a job for it, with no actor.
func (b *AzureBoards) assignment(item azdo.WorkItem) Assignment {
	fields := item.Fields
	issue := boardsIssue(fields.Project, item.ID)
	labels := fields.TagList()
	if strings.EqualFold(fields.Type, "Bug") && !azdo.HasTag(labels, "bug") {
		labels = append(labels, "bug")
	}
	repository, area := b.Routes.Route(fields.Project, fields.AreaPath)
	if area == "" {
		area = fields.AreaPath
	}
	identifier := strings.TrimSpace(fields.Type + " " + strconv.Itoa(item.ID))
	return Assignment{
		Key:        b.Name() + ":" + issue,
		Issue:      issue,
		Identifier: identifier,
		Ref:        strconv.Itoa(item.ID),
		Title:      fields.Title,
		Body:       workItemBody(fields),
		URL:        azdo.WorkItemURL(b.Organization, fields.Project, item.ID),
		Project:    fields.Project,
		Team:       area,
		Repo:       repository,
		Labels:     labels,
		UpdatedAt:  fields.ChangedDate.Time,
	}
}

// workItemBody is a work item's text: its description, and its repro steps and
// acceptance criteria when it has them.
func workItemBody(fields azdo.WorkItemFields) string {
	var parts []string
	if text := azdo.Text(fields.Description); text != "" {
		parts = append(parts, text)
	}
	if text := azdo.Text(fields.ReproSteps); text != "" {
		parts = append(parts, "Repro steps:\n"+text)
	}
	if text := azdo.Text(fields.AcceptanceCriteria); text != "" {
		parts = append(parts, "Acceptance criteria:\n"+text)
	}
	return strings.Join(parts, "\n\n")
}

// tagger reads a work item's history for who last added the tag, and when.
// It fails closed, with no one, when the tag was taken off since, or the
// history is too long to read whole.
func (b *AzureBoards) tagger(ctx context.Context, id int) (string, time.Time, error) {
	updates, err := b.Client.Updates(ctx, b.Organization, id)
	if errors.Is(err, azdo.ErrLongHistory) {
		return "", time.Time{}, nil
	}
	if err != nil {
		return "", time.Time{}, err
	}
	var actor string
	var givenAt time.Time
	for _, event := range tagEvents(updates) {
		if !strings.EqualFold(event.Label, b.tag()) {
			continue
		}
		actor, givenAt = "", event.At
		if event.Added {
			actor = event.Actor
		}
	}
	return actor, givenAt, nil
}

// tagEvents are the tags a work item's updates put on and took off it,
// oldest first, each by who made the update.
func tagEvents(updates []azdo.WorkItemUpdate) []LabelEvent {
	var events []LabelEvent
	for _, update := range updates {
		change, ok := update.Fields["System.Tags"]
		if !ok {
			continue
		}
		before := azdo.SplitTags(fieldText(change.OldValue))
		after := azdo.SplitTags(fieldText(change.NewValue))
		for _, tag := range after {
			if !azdo.HasTag(before, tag) {
				events = append(events, LabelEvent{Label: tag, Added: true, Actor: update.RevisedByName(), At: update.ChangedAt()})
			}
		}
		for _, tag := range before {
			if !azdo.HasTag(after, tag) {
				events = append(events, LabelEvent{Label: tag, Actor: update.RevisedByName(), At: update.ChangedAt()})
			}
		}
	}
	return events
}

// LabelHistory reads every tag put on or taken off a work item, and by whom.
func (b *AzureBoards) LabelHistory(ctx context.Context, issue string) ([]LabelEvent, error) {
	_, id, err := parseBoardsIssue(issue)
	if err != nil {
		return nil, err
	}
	updates, err := b.Client.Updates(ctx, b.Organization, id)
	if errors.Is(err, azdo.ErrLongHistory) {
		return nil, ErrLongLabelHistory
	}
	if err != nil {
		return nil, err
	}
	return tagEvents(updates), nil
}

func fieldText(value any) string {
	text, _ := value.(string)
	return text
}

// category is the state category of a work item's state.
func (b *AzureBoards) category(ctx context.Context, item azdo.WorkItem) (string, error) {
	states, err := b.typeStates(ctx, item.Fields.Project, item.Fields.Type)
	if err != nil {
		return "", err
	}
	for _, state := range states {
		if strings.EqualFold(state.Name, item.Fields.State) {
			return state.Category, nil
		}
	}
	return azdo.CategoryInProgress, nil
}

// typeStates reads a work item type's states once.
func (b *AzureBoards) typeStates(ctx context.Context, project, workItemType string) ([]azdo.WorkItemState, error) {
	key := strings.ToLower(project + "\x00" + workItemType)
	b.mu.Lock()
	states, ok := b.states[key]
	b.mu.Unlock()
	if ok {
		return states, nil
	}
	states, err := b.Client.States(ctx, b.Organization, project, workItemType)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	if b.states == nil {
		b.states = map[string][]azdo.WorkItemState{}
	}
	b.states[key] = states
	b.mu.Unlock()
	return states, nil
}

// firstState is the first state of a category a work item's type has, or ""
// when it has none.
func (b *AzureBoards) firstState(ctx context.Context, item azdo.WorkItem, category string) (string, error) {
	states, err := b.typeStates(ctx, item.Fields.Project, item.Fields.Type)
	if err != nil {
		return "", err
	}
	for _, state := range states {
		if state.Category == category {
			return state.Name, nil
		}
	}
	return "", nil
}

// move changes a work item's tags and, when to is a category, moves it to
// that category's first state if it is in a state of one of from. It reads
// the work item again and retries once if someone changed it meanwhile.
func (b *AzureBoards) move(ctx context.Context, issue string, add, remove []string, from []string, to, assign string) error {
	_, id, err := parseBoardsIssue(issue)
	if err != nil {
		return err
	}
	for attempt := 0; ; attempt++ {
		item, err := b.Client.WorkItem(ctx, b.Organization, id)
		if err != nil {
			return err
		}
		patch, err := b.change(ctx, item, add, remove, from, to, assign)
		if err != nil || len(patch) == 0 {
			return err
		}
		_, err = b.Client.UpdateWorkItem(ctx, b.Organization, id, item.Rev, patch)
		var failure *azdo.Error
		if attempt == 0 && errors.As(err, &failure) && (failure.Status == 409 || failure.Status == 412 || (failure.Status == 400 && strings.Contains(failure.Message, "rev"))) {
			continue
		}
		return err
	}
}

func (b *AzureBoards) change(ctx context.Context, item azdo.WorkItem, add, remove []string, from []string, to, assign string) (azdo.JSONPatch, error) {
	var patch azdo.JSONPatch
	tags := item.Fields.TagList()
	kept := make([]string, 0, len(tags)+len(add))
	for _, tag := range tags {
		if !azdo.HasTag(remove, tag) {
			kept = append(kept, tag)
		}
	}
	for _, tag := range add {
		if tag != "" && !azdo.HasTag(kept, tag) {
			kept = append(kept, tag)
		}
	}
	if azdo.JoinTags(kept) != azdo.JoinTags(tags) {
		patch = append(patch, azdo.PatchOperation{Op: "add", Path: "/fields/System.Tags", Value: azdo.JoinTags(kept)})
	}
	if to != "" {
		category, err := b.category(ctx, item)
		if err != nil {
			return nil, err
		}
		if containsFold(from, category) {
			state, err := b.firstState(ctx, item, to)
			if err != nil {
				return nil, err
			}
			if state != "" && !strings.EqualFold(state, item.Fields.State) {
				patch = append(patch, azdo.PatchOperation{Op: "add", Path: "/fields/System.State", Value: state})
			}
		}
	}
	// Only someone no one is assigned to gets an assignee: a person's choice
	// stands.
	if assign != "" && item.Fields.Assignee() == "" {
		patch = append(patch, azdo.PatchOperation{Op: "add", Path: "/fields/System.AssignedTo", Value: assign})
	}
	return patch, nil
}

func (b *AzureBoards) inProgressTags() []string {
	if tag := strings.TrimSpace(b.InProgressTag); tag != "" {
		return []string{tag}
	}
	return nil
}

// Start moves a work item to In Progress and says Machinist is on it. It tags
// the work item for Machinist too, which a work item an approved plan filed
// does not carry yet: a job goes on only while its work item has the tag.
//
// A work item no one is assigned goes to owner, the job's, in the same
// change. Otherwise a process that assigns whoever moves a work item to its
// In Progress state, as Agile's does, would give it to the person whose token
// Machinist uses. When owner cannot be assigned, the work item moves anyway
// and the start comment says why.
func (b *AzureBoards) Start(ctx context.Context, issue, owner string) error {
	add := append([]string{b.tag()}, b.inProgressTags()...)
	assignee, note, err := b.assignee(ctx, owner)
	if err != nil {
		return err
	}
	err = b.move(ctx, issue, add, nil, []string{azdo.CategoryProposed}, azdo.CategoryInProgress, assignee)
	var failure *azdo.Error
	if assignee != "" && errors.As(err, &failure) && refusedAssignee(failure) {
		note = fmt.Sprintf("Machinist could not assign this work item to %s, who owns the job: %s", assignee, failure.Message)
		err = b.move(ctx, issue, add, nil, []string{azdo.CategoryProposed}, azdo.CategoryInProgress, "")
	}
	if err != nil {
		return err
	}
	comment := boardsStart
	if note != "" {
		comment += "\n\n" + note
	}
	return b.Comment(ctx, issue, comment)
}

// assignee is the sign-in name a job's work item goes to: the Azure DevOps
// account its owner linked for this organization. With none, it is empty,
// with a note saying why when there is an owner to name.
func (b *AzureBoards) assignee(ctx context.Context, owner string) (string, string, error) {
	if owner == "" || b.People == nil {
		return "", "", nil
	}
	account, err := b.People.LinkedAzureDevOps(ctx, owner, b.Organization)
	if errors.Is(err, tickets.ErrNotFound) || (err == nil && strings.TrimSpace(account.Email) == "") {
		return "", fmt.Sprintf("Machinist could not assign this work item to the job's owner: they have not linked an Azure DevOps account for %s on My Account in Machinist.", b.Organization), nil
	}
	if err != nil {
		return "", "", fmt.Errorf("find the Azure DevOps account of the job's owner: %w", err)
	}
	return strings.TrimSpace(account.Email), "", nil
}

// Reassign gives a work item to the person to, whose runner runs its job now,
// while it is still from's: the person Machinist gave it to before, or no
// one's when from is empty. Someone who gave it to anyone else meant to, so
// it stays theirs. When to cannot be assigned, the work item stays as it is
// and a comment says why.
func (b *AzureBoards) Reassign(ctx context.Context, issue, from, to string) error {
	if b.People == nil || to == "" {
		return nil
	}
	_, id, err := parseBoardsIssue(issue)
	if err != nil {
		return err
	}
	target, err := b.People.LinkedAzureDevOps(ctx, to, b.Organization)
	if errors.Is(err, tickets.ErrNotFound) || (err == nil && strings.TrimSpace(target.Email) == "") {
		return b.Comment(ctx, issue, fmt.Sprintf("A teammate's runner is running this job, but Machinist could not assign this work item to them: they have not linked an Azure DevOps account for %s on My Account in Machinist.", b.Organization))
	}
	if err != nil {
		return fmt.Errorf("find the Azure DevOps account of the runner's owner: %w", err)
	}
	previous := ""
	if from != "" {
		account, err := b.People.LinkedAzureDevOps(ctx, from, b.Organization)
		if err != nil && !errors.Is(err, tickets.ErrNotFound) {
			return fmt.Errorf("find the Azure DevOps account of the work item's assignee: %w", err)
		}
		previous = strings.TrimSpace(account.Email)
	}
	email := strings.TrimSpace(target.Email)
	who := cmp.Or(strings.TrimSpace(target.Name), email)
	for attempt := 0; ; attempt++ {
		item, err := b.Client.WorkItem(ctx, b.Organization, id)
		if err != nil {
			return err
		}
		assigned := item.Fields.Assignee()
		if strings.EqualFold(assigned, email) || !strings.EqualFold(assigned, previous) {
			return nil
		}
		patch := azdo.JSONPatch{{Op: "add", Path: "/fields/System.AssignedTo", Value: email}}
		_, err = b.Client.UpdateWorkItem(ctx, b.Organization, id, item.Rev, patch)
		var failure *azdo.Error
		if attempt == 0 && errors.As(err, &failure) && (failure.Status == 409 || failure.Status == 412 || (failure.Status == 400 && strings.Contains(failure.Message, "rev"))) {
			continue
		}
		if errors.As(err, &failure) && refusedAssignee(failure) {
			return b.Comment(ctx, issue, fmt.Sprintf("%s's runner is running this job, but Machinist could not assign this work item to them: %s", who, failure.Message))
		}
		if err != nil {
			return err
		}
		return b.Comment(ctx, issue, fmt.Sprintf("Machinist assigned this work item to %s, whose runner is running the job.", who))
	}
}

// refusedAssignee says whether Azure DevOps turned a change down for its
// Assigned To, as it does for someone who is not in the organization.
func refusedAssignee(failure *azdo.Error) bool {
	return failure.Status == http.StatusBadRequest && strings.Contains(strings.ToLower(failure.Message), "assigned to")
}

// Return moves a work item back out of In Progress, with a comment. The tag
// stays, so a reply runs the job again.
func (b *AzureBoards) Return(ctx context.Context, issue, comment string) error {
	if err := b.move(ctx, issue, nil, b.inProgressTags(), []string{azdo.CategoryInProgress}, azdo.CategoryProposed, ""); err != nil {
		return err
	}
	return b.Comment(ctx, issue, comment)
}

// Fail moves a work item back out of In Progress and says why.
func (b *AzureBoards) Fail(ctx context.Context, issue, reason string) error {
	return b.Return(ctx, issue, "Machinist's job failed: "+reason+"\n\nReply here to tell it what to change, and it will run again.")
}

// Finish takes the tags off a work item and moves it to its first Completed
// state, because its pull request merged.
func (b *AzureBoards) Finish(ctx context.Context, issue string) error {
	remove := append([]string{b.tag()}, b.inProgressTags()...)
	from := []string{azdo.CategoryProposed, azdo.CategoryInProgress, azdo.CategoryResolved}
	if err := b.move(ctx, issue, nil, remove, from, azdo.CategoryCompleted, ""); err != nil {
		return err
	}
	return b.Comment(ctx, issue, boardsFinish)
}

// Comment posts body on a work item, signed so Machinist knows it later.
func (b *AzureBoards) Comment(ctx context.Context, issue, body string) error {
	project, id, err := parseBoardsIssue(issue)
	if err != nil {
		return err
	}
	return b.Client.AddComment(ctx, b.Organization, project, id, azdo.HTML(body)+"<p><sub>"+boardsSignature+"</sub></p>")
}

// isMachinists reports whether a comment is one Machinist posted.
func isMachinists(text string) bool {
	return strings.HasSuffix(azdo.Text(text), boardsSignature)
}

// Replies returns the comments people left on the open work items tagged for
// Machinist, created after since and, unless until is zero, no later than
// until, oldest first.
func (b *AzureBoards) Replies(ctx context.Context, since, until time.Time) ([]Reply, error) {
	items, err := b.tagged(ctx, time.Time{})
	if err != nil {
		return nil, err
	}
	var replies []Reply
	for _, item := range items {
		comments, more, err := b.Client.Comments(ctx, b.Organization, item.Fields.Project, item.ID, maxBoardsCommentPages)
		if err != nil {
			return nil, err
		}
		if more {
			return nil, fmt.Errorf("azure boards: work item %d has more comments than Machinist reads at once: %w", item.ID, ErrTooManyReplies)
		}
		issue := boardsIssue(item.Fields.Project, item.ID)
		for _, comment := range comments {
			at := comment.CreatedDate.Time
			if comment.IsDeleted || !at.After(since) || (!until.IsZero() && at.After(until)) {
				continue
			}
			body := azdo.Text(comment.Text)
			if comment.Author() == "" || body == "" || isMachinists(comment.Text) {
				continue
			}
			replies = append(replies, Reply{
				Key:       b.Name() + ":" + issue,
				ID:        strconv.Itoa(item.ID) + "-" + strconv.Itoa(comment.ID),
				Issue:     issue,
				Author:    comment.Author(),
				Body:      body,
				CreatedAt: at,
			})
		}
	}
	sort.SliceStable(replies, func(i, j int) bool { return replies[i].CreatedAt.Before(replies[j].CreatedAt) })
	return replies, nil
}

var _ issueReader = (*AzureBoards)(nil)

// ReadIssue reads one work item, which an approved plan filed for the
// repository repo, and whether it is still to be done. A work item that is
// gone, or that Machinist cannot see, is not open.
func (b *AzureBoards) ReadIssue(ctx context.Context, repo string, number int) (Assignment, bool, error) {
	item, err := b.Client.WorkItem(ctx, b.Organization, number)
	var failure *azdo.Error
	if errors.As(err, &failure) && (failure.Status == 404 || failure.Status == 403) {
		return Assignment{}, false, nil
	}
	if err != nil {
		return Assignment{}, false, err
	}
	category, err := b.category(ctx, item)
	if err != nil {
		return Assignment{}, false, err
	}
	assignment := b.assignment(item)
	// The plan's repository, whatever the work item's project routes to.
	assignment.Repo = repo
	return assignment, isOpenCategory(category), nil
}

// States reads whether each work item still carries the tag (Assigned) and is
// still to be done (Active). A work item that is gone is left out.
func (b *AzureBoards) States(ctx context.Context, issues []string) (map[string]IssueState, error) {
	ids := make([]int, 0, len(issues))
	byID := make(map[int]string, len(issues))
	for _, issue := range issues {
		_, id, err := parseBoardsIssue(issue)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
		byID[id] = issue
	}
	items, err := b.Client.WorkItems(ctx, b.Organization, ids)
	if err != nil {
		return nil, err
	}
	states := make(map[string]IssueState, len(items))
	for _, item := range items {
		category, err := b.category(ctx, item)
		if err != nil {
			return nil, err
		}
		// By ID, which a work item keeps when it moves to another project.
		states[byID[item.ID]] = IssueState{Assigned: azdo.HasTag(item.Fields.TagList(), b.tag()), Active: isOpenCategory(category)}
	}
	return states, nil
}
