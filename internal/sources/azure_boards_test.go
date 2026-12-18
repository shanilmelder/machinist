package sources

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/azdo"
	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/tickets"
)

// fakeBoards is a small Azure Boards: work items in project Platform, with an
// Agile process's states.
type fakeBoards struct {
	mu       sync.Mutex
	items    map[int]*azdo.WorkItem
	updates  map[int][]map[string]any
	comments map[int][]map[string]any
	patches  [][]azdo.PatchOperation
	queries  []string
	// strangers are sign-in names the organization does not know, which it
	// refuses as a work item's Assigned To.
	strangers []string
}

var (
	itemPath     = regexp.MustCompile(`^/contoso/_apis/wit/workitems/(\d+)$`)
	updatesPath  = regexp.MustCompile(`^/contoso/_apis/wit/workitems/(\d+)/updates$`)
	commentsPath = regexp.MustCompile(`^/contoso/platform/_apis/wit/workitems/(\d+)/comments$`)
)

func (f *fakeBoards) serve(t *testing.T) *azdo.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		path := strings.ToLower(r.URL.Path)
		body, _ := io.ReadAll(r.Body)
		reply := func(value any) { _ = json.NewEncoder(w).Encode(value) }
		switch {
		case r.Method == http.MethodPost && path == "/contoso/platform/_apis/wit/wiql":
			var query struct{ Query string }
			_ = json.Unmarshal(body, &query)
			f.queries = append(f.queries, query.Query)
			var ids []map[string]int
			for id := 1; id <= len(f.items)+5; id++ {
				if _, ok := f.items[id]; ok {
					ids = append(ids, map[string]int{"id": id})
				}
			}
			reply(map[string]any{"workItems": ids})
		case r.Method == http.MethodPost && path == "/contoso/_apis/wit/workitemsbatch":
			var request struct{ IDs []int }
			_ = json.Unmarshal(body, &request)
			var found []*azdo.WorkItem
			for _, id := range request.IDs {
				found = append(found, f.items[id])
			}
			reply(map[string]any{"value": found})
		case path == "/contoso/platform/_apis/wit/workitemtypes/bug/states" || path == "/contoso/platform/_apis/wit/workitemtypes/user story/states":
			reply(map[string]any{"value": []map[string]string{
				{"name": "New", "category": "Proposed"}, {"name": "Active", "category": "InProgress"},
				{"name": "Resolved", "category": "Resolved"}, {"name": "Closed", "category": "Completed"}, {"name": "Removed", "category": "Removed"},
			}})
		case updatesPath.MatchString(path):
			id, _ := strconv.Atoi(updatesPath.FindStringSubmatch(path)[1])
			reply(map[string]any{"value": f.updates[id]})
		case itemPath.MatchString(path) && r.Method == http.MethodGet:
			id, _ := strconv.Atoi(itemPath.FindStringSubmatch(path)[1])
			reply(f.items[id])
		case itemPath.MatchString(path) && r.Method == http.MethodPatch:
			id, _ := strconv.Atoi(itemPath.FindStringSubmatch(path)[1])
			if r.Header.Get("Content-Type") != "application/json-patch+json" {
				t.Errorf("patch content type = %q", r.Header.Get("Content-Type"))
			}
			var patch []azdo.PatchOperation
			_ = json.Unmarshal(body, &patch)
			f.patches = append(f.patches, patch)
			item := f.items[id]
			for _, op := range patch {
				if op.Path == "/fields/System.AssignedTo" && slices.Contains(f.strangers, op.Value.(string)) {
					w.WriteHeader(http.StatusBadRequest)
					reply(map[string]string{"message": "TF401320: Rule Error for field Assigned To. Error code: Required, HasValues, LimitedToValues, AllowsOldValue, InvalidEmpty."})
					return
				}
			}
			for _, op := range patch {
				switch op.Path {
				case "/rev":
					if int(op.Value.(float64)) != item.Rev {
						w.WriteHeader(http.StatusPreconditionFailed)
						return
					}
				case "/fields/System.Tags":
					item.Fields.Tags = op.Value.(string)
				case "/fields/System.State":
					item.Fields.State = op.Value.(string)
				case "/fields/System.AssignedTo":
					item.Fields.AssignedTo.UniqueName = op.Value.(string)
				}
			}
			item.Rev++
			reply(item)
		case commentsPath.MatchString(path) && r.Method == http.MethodGet:
			id, _ := strconv.Atoi(commentsPath.FindStringSubmatch(path)[1])
			reply(map[string]any{"comments": f.comments[id]})
		case commentsPath.MatchString(path) && r.Method == http.MethodPost:
			id, _ := strconv.Atoi(commentsPath.FindStringSubmatch(path)[1])
			var comment struct{ Text string }
			_ = json.Unmarshal(body, &comment)
			f.comments[id] = append(f.comments[id], map[string]any{
				"id": len(f.comments[id]) + 1, "text": comment.Text, "createdDate": time.Now().UTC().Format(time.RFC3339),
				"createdBy": map[string]string{"uniqueName": "alice@contoso.com"},
			})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	client := azdo.New(azdo.PAT("pat"))
	client.BaseURL = server.URL
	return client
}

var boardsSince = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func workItem(id int, workItemType, state, tags, area string, changed time.Time) *azdo.WorkItem {
	item := &azdo.WorkItem{ID: id, Rev: 3}
	item.Fields.Title = "Fix the login page"
	item.Fields.Type = workItemType
	item.Fields.State = state
	item.Fields.Tags = tags
	item.Fields.Project = "Platform"
	item.Fields.AreaPath = area
	item.Fields.ChangedDate = azdo.Time{Time: changed}
	return item
}

func tagUpdate(by string, at time.Time, before, after string) map[string]any {
	return map[string]any{
		"rev":       1,
		"revisedBy": map[string]string{"uniqueName": by},
		"fields": map[string]any{
			"System.Tags":        map[string]string{"oldValue": before, "newValue": after},
			"System.ChangedDate": map[string]string{"newValue": at.Format(time.RFC3339)},
		},
	}
}

func newBoards(t *testing.T) (*AzureBoards, *fakeBoards) {
	fake := &fakeBoards{
		items: map[int]*azdo.WorkItem{
			7: workItem(7, "Bug", "New", "machinist; pipeline:quick", `Platform\Web\Login`, boardsSince.Add(time.Hour)),
			8: workItem(8, "User Story", "Closed", "machinist", `Platform`, boardsSince.Add(time.Hour)),
		},
		updates: map[int][]map[string]any{
			7: {
				{"rev": 1, "revisedBy": map[string]string{"uniqueName": "bob@contoso.com"}, "fields": map[string]any{"System.Title": map[string]string{"newValue": "Fix"}}},
				tagUpdate("mallory@contoso.com", boardsSince.Add(10*time.Minute), "", "machinist"),
				tagUpdate("bob@contoso.com", boardsSince.Add(20*time.Minute), "machinist", ""),
				tagUpdate("alice@contoso.com", boardsSince.Add(30*time.Minute), "", "Machinist; pipeline:quick"),
			},
		},
		comments: map[int][]map[string]any{},
	}
	fake.items[7].Fields.Description = "<div>The <b>Sign in</b> button &amp; link</div><ul><li>does nothing</li></ul>"
	fake.items[7].Fields.ReproSteps = "<p>Click it.</p>"
	return &AzureBoards{
		Client:        fake.serve(t),
		Organization:  "contoso",
		Projects:      []string{"Platform"},
		Routes:        BoardsRoutes{Projects: map[string]string{"Platform": "dev.azure.com/contoso/Platform/api"}, AreaPaths: map[string]string{`Platform\Web`: "owner/web"}},
		InProgressTag: "in-progress",
	}, fake
}

func TestBoardsAssignsOpenTaggedWorkItemsWithWhoTaggedThem(t *testing.T) {
	boards, fake := newBoards(t)
	assignments, err := boards.Assignments(t.Context(), boardsSince)
	if err != nil {
		t.Fatal(err)
	}
	if len(assignments) != 1 {
		t.Fatalf("assignments = %+v, want only the open work item", assignments)
	}
	got := assignments[0]
	if got.Key != "azure-boards:Platform/7" || got.Issue != "Platform/7" || got.Ref != "7" || got.Identifier != "Bug 7" {
		t.Fatalf("assignment = %+v", got)
	}
	if got.Actor != "alice@contoso.com" || !got.GivenAt.Equal(boardsSince.Add(30*time.Minute)) {
		t.Fatalf("actor = %q at %v, want the last person to add the tag", got.Actor, got.GivenAt)
	}
	if got.Repo != "owner/web" || got.Team != `Platform\Web` {
		t.Fatalf("routed to %q by %q, want the area path's repository", got.Repo, got.Team)
	}
	if got.Body != "The Sign in button & link\n\n- does nothing\n\nRepro steps:\nClick it." {
		t.Fatalf("body = %q", got.Body)
	}
	if !azdo.HasTag(got.Labels, "bug") || !azdo.HasTag(got.Labels, "pipeline:quick") {
		t.Fatalf("labels = %v", got.Labels)
	}
	if got.URL != "https://dev.azure.com/contoso/Platform/_workitems/edit/7" {
		t.Fatalf("url = %q", got.URL)
	}
	if query := fake.queries[0]; !strings.Contains(query, "[System.Tags] CONTAINS 'machinist'") || !strings.Contains(query, "[System.ChangedDate] > '2026-12-01T09:00:00.0000000Z'") {
		t.Fatalf("query = %s", query)
	}
}

func TestBoardsIgnoresATagSomeoneTookOff(t *testing.T) {
	boards, fake := newBoards(t)
	fake.updates[7] = append(fake.updates[7], tagUpdate("bob@contoso.com", boardsSince.Add(40*time.Minute), "machinist", ""))
	assignments, err := boards.Assignments(t.Context(), boardsSince)
	if err != nil {
		t.Fatal(err)
	}
	if assignments[0].Actor != "" {
		t.Fatalf("actor = %q, want no one", assignments[0].Actor)
	}
}

func TestBoardsMovesAWorkItemAlongItsProcess(t *testing.T) {
	boards, fake := newBoards(t)
	if err := boards.Start(t.Context(), "Platform/7", ""); err != nil {
		t.Fatal(err)
	}
	item := fake.items[7]
	if item.Fields.State != "Active" || !azdo.HasTag(item.Fields.TagList(), "in-progress") {
		t.Fatalf("after Start: state %q, tags %q", item.Fields.State, item.Fields.Tags)
	}
	if first := fake.patches[0][0]; first.Op != "test" || first.Path != "/rev" {
		t.Fatalf("patch = %+v, want it to test the revision first", fake.patches[0])
	}
	if text := fake.comments[7][0]["text"].(string); !strings.Contains(text, "Machinist started a job") || !strings.HasSuffix(text, "<p><sub>Posted by Machinist</sub></p>") {
		t.Fatalf("comment = %q", text)
	}
	if err := boards.Fail(t.Context(), "Platform/7", "tests failed"); err != nil {
		t.Fatal(err)
	}
	if item.Fields.State != "New" || azdo.HasTag(item.Fields.TagList(), "in-progress") || !azdo.HasTag(item.Fields.TagList(), "machinist") {
		t.Fatalf("after Fail: state %q, tags %q", item.Fields.State, item.Fields.Tags)
	}
	if err := boards.Finish(t.Context(), "Platform/7"); err != nil {
		t.Fatal(err)
	}
	if item.Fields.State != "Closed" || azdo.HasTag(item.Fields.TagList(), "machinist") || !azdo.HasTag(item.Fields.TagList(), "pipeline:quick") {
		t.Fatalf("after Finish: state %q, tags %q", item.Fields.State, item.Fields.Tags)
	}
}

func TestBoardsRetriesAChangeSomeoneMadeMeanwhile(t *testing.T) {
	boards, fake := newBoards(t)
	raced := false
	boards.Client.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPatch && !raced {
			raced = true
			fake.mu.Lock()
			fake.items[7].Rev++
			fake.mu.Unlock()
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	if err := boards.Start(t.Context(), "Platform/7", ""); err != nil {
		t.Fatal(err)
	}
	if len(fake.patches) != 2 || fake.items[7].Fields.State != "Active" {
		t.Fatalf("patches = %d, state = %q", len(fake.patches), fake.items[7].Fields.State)
	}
}

// people are members' linked Azure DevOps accounts, by user ID.
type people map[string]tickets.LinkedAccount

func (p people) LinkedAzureDevOps(_ context.Context, userID, organization string) (tickets.LinkedAccount, error) {
	account, ok := p[userID]
	if !ok || !strings.EqualFold(account.Organization, organization) {
		return tickets.LinkedAccount{}, tickets.ErrNotFound
	}
	return account, nil
}

func TestBoardsAssignsAStartedWorkItemToTheJobsOwner(t *testing.T) {
	boards, fake := newBoards(t)
	boards.People = people{"usr_bob": {Organization: "contoso", Email: "bob@contoso.com"}}
	if err := boards.Start(t.Context(), "Platform/7", "usr_bob"); err != nil {
		t.Fatal(err)
	}
	item := fake.items[7]
	if item.Fields.State != "Active" || item.Fields.Assignee() != "bob@contoso.com" {
		t.Fatalf("state %q, assigned to %q; want Active and bob", item.Fields.State, item.Fields.Assignee())
	}
	// One change moves and assigns it, so the process never assigns the
	// person whose token Machinist uses in between.
	if len(fake.patches) != 1 {
		t.Fatalf("patches = %+v, want one", fake.patches)
	}
	if text := fake.comments[7][0]["text"].(string); strings.Contains(text, "could not assign") {
		t.Fatalf("comment = %q", text)
	}
}

func TestBoardsKeepsTheAssigneeAPersonChose(t *testing.T) {
	boards, fake := newBoards(t)
	boards.People = people{"usr_bob": {Organization: "contoso", Email: "bob@contoso.com"}}
	fake.items[7].Fields.AssignedTo.UniqueName = "carol@contoso.com"
	if err := boards.Start(t.Context(), "Platform/7", "usr_bob"); err != nil {
		t.Fatal(err)
	}
	if got := fake.items[7].Fields.Assignee(); got != "carol@contoso.com" {
		t.Fatalf("assigned to %q, want carol still", got)
	}
	for _, op := range fake.patches[0] {
		if op.Path == "/fields/System.AssignedTo" {
			t.Fatalf("patch = %+v, want Assigned To left alone", fake.patches[0])
		}
	}
}

func TestBoardsSaysWhyItAssignedNoOne(t *testing.T) {
	for _, test := range []struct {
		name    string
		people  people
		refused bool
		want    string
	}{
		{name: "no linked account", people: people{}, want: "have not linked an Azure DevOps account for contoso"},
		{name: "a linked account for another organization", people: people{"usr_bob": {Organization: "fabrikam", Email: "bob@fabrikam.com"}}, want: "have not linked an Azure DevOps account for contoso"},
		{name: "someone the organization refuses", people: people{"usr_bob": {Organization: "contoso", Email: "bob@contoso.com"}}, refused: true, want: "could not assign this work item to bob@contoso.com, who owns the job: TF401320"},
	} {
		t.Run(test.name, func(t *testing.T) {
			boards, fake := newBoards(t)
			boards.People = test.people
			if test.refused {
				fake.strangers = []string{"bob@contoso.com"}
			}
			if err := boards.Start(t.Context(), "Platform/7", "usr_bob"); err != nil {
				t.Fatal(err)
			}
			item := fake.items[7]
			if item.Fields.State != "Active" || item.Fields.Assignee() != "" {
				t.Fatalf("state %q, assigned to %q; want Active and no one", item.Fields.State, item.Fields.Assignee())
			}
			if text := fake.comments[7][0]["text"].(string); !strings.Contains(text, "Machinist started a job") || !strings.Contains(text, test.want) {
				t.Fatalf("comment = %q, want it to say %q", text, test.want)
			}
		})
	}
}

func TestBoardsAssignsNoOneForAJobWithNoOwner(t *testing.T) {
	boards, fake := newBoards(t)
	boards.People = people{}
	if err := boards.Start(t.Context(), "Platform/7", ""); err != nil {
		t.Fatal(err)
	}
	if text := fake.comments[7][0]["text"].(string); strings.Contains(text, "could not assign") || fake.items[7].Fields.Assignee() != "" {
		t.Fatalf("comment = %q, assigned to %q", text, fake.items[7].Fields.Assignee())
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBoardsReadsPeoplesRepliesButNotItsOwn(t *testing.T) {
	boards, fake := newBoards(t)
	fake.comments[7] = []map[string]any{
		{"id": 1, "text": "<p>Before</p>", "createdDate": boardsSince.Add(-time.Minute).Format(time.RFC3339), "createdBy": map[string]string{"uniqueName": "alice@contoso.com"}},
		{"id": 2, "text": "<p>Machinist started a job.</p><p><sub>Posted by Machinist</sub></p>", "createdDate": boardsSince.Add(time.Minute).Format(time.RFC3339), "createdBy": map[string]string{"uniqueName": "alice@contoso.com"}},
		{"id": 3, "text": "<div>Use the <i>new</i> API</div>", "createdDate": boardsSince.Add(2 * time.Minute).Format(time.RFC3339), "createdBy": map[string]string{"uniqueName": "alice@contoso.com"}},
		{"id": 4, "text": "<p>Gone</p>", "isDeleted": true, "createdDate": boardsSince.Add(3 * time.Minute).Format(time.RFC3339), "createdBy": map[string]string{"uniqueName": "alice@contoso.com"}},
	}
	replies, err := boards.Replies(t.Context(), boardsSince, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(replies) != 1 || replies[0].Body != "Use the new API" || replies[0].ID != "7-3" || replies[0].Key != "azure-boards:Platform/7" || replies[0].Author != "alice@contoso.com" {
		t.Fatalf("replies = %+v", replies)
	}
	if replies, _ := boards.Replies(t.Context(), boardsSince, boardsSince.Add(time.Minute)); len(replies) != 0 {
		t.Fatalf("replies until a minute in = %+v", replies)
	}
}

func TestBoardsStatesSayWhetherAJobShouldGoOn(t *testing.T) {
	boards, _ := newBoards(t)
	states, err := boards.States(t.Context(), []string{"Platform/7", "Platform/8", "Platform/9"})
	if err != nil {
		t.Fatal(err)
	}
	if got := states["Platform/7"]; !got.Assigned || !got.Active {
		t.Fatalf("open work item = %+v", got)
	}
	if got := states["Platform/8"]; !got.Assigned || got.Active {
		t.Fatalf("closed work item = %+v", got)
	}
	if _, found := states["Platform/9"]; found {
		t.Fatal("a missing work item has a state")
	}
}

func TestBoardsRoutesTheDeepestAreaPathFirst(t *testing.T) {
	routes := BoardsRoutes{
		Projects:  map[string]string{"Platform": "p/default"},
		AreaPaths: map[string]string{`Platform\Web`: "p/web", `Platform\Web\Login`: "p/login", `Platform\Webhooks`: "p/hooks"},
	}
	for area, want := range map[string]string{
		`Platform\Web\Login\Forms`: "p/login",
		`Platform\Web`:             "p/web",
		`platform\webhooks`:        "p/hooks",
		`Platform\Data`:            "p/default",
	} {
		if got, _ := routes.Route("Platform", area); got != want {
			t.Errorf("%s: routed to %q, want %q", area, got, want)
		}
	}
	if got, _ := routes.Route("Other", `Other\Team`); got != "" {
		t.Fatalf("an unmapped project routed to %q", got)
	}
}

func TestATaggedWorkItemStartsAJobAndMovesToInProgress(t *testing.T) {
	boards, fake := newBoards(t)
	store, err := tickets.Open(filepath.Join(t.TempDir(), "tickets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	repos := boards.Routes.Repositories()
	for _, repo := range repos {
		giveProject(t, store, repo)
	}
	// Alice linked the Azure DevOps account that tags the work item.
	invite, _, err := store.CreateInvite(t.Context(), tickets.UserRoleMember, "", "alice@home.example", "cli")
	if err != nil {
		t.Fatal(err)
	}
	alice, err := store.ResolveMicrosoftLogin(t.Context(), tickets.MicrosoftProfile{TenantID: "t", ObjectID: "alice", Email: "alice@home.example"}, invite.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.LinkAccount(t.Context(), tickets.LinkedAccount{UserID: alice.User.ID, Provider: tickets.ProviderAzureDevOps, Organization: "contoso", Subject: "vsid-alice", Email: "Alice@Contoso.com"}); err != nil {
		t.Fatal(err)
	}
	boards.People = store
	var log bytes.Buffer
	poller := &Poller{
		Tracker: boards,
		Rules:   TrackerRules{AllowedUsers: []string{"Alice@contoso.com"}, CaseInsensitiveUsers: true, Repositories: repos},
		Intake: &Intake{
			Store:         store,
			DefaultPreset: "default",
			Repositories:  repos,
			Presets: func(name string) (factory.Preset, bool) {
				return factory.Preset{Name: name}, name == "default" || name == "quick"
			},
		},
		Store:          store,
		Interval:       time.Minute,
		MaxJobsPerHour: 10,
		Log:            &log,
		now:            func() time.Time { return boardsSince },
	}
	if err := poller.Poll(t.Context()); err != nil {
		t.Fatalf("poll: %v\n%s", err, log.String())
	}
	listed, err := store.ListTickets(t.Context(), tickets.TicketFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 {
		t.Fatalf("jobs = %+v\nlog:\n%s", listed, log.String())
	}
	job := listed[0]
	if job.Source != AzureBoardsName || job.Repo != "owner/web" || job.Agent != "quick" || job.SourceURL != "https://dev.azure.com/contoso/Platform/_workitems/edit/7" {
		t.Fatalf("job = %+v", job)
	}
	if job.OwnerUserID != alice.User.ID {
		t.Fatalf("job owner = %q, want alice (%s), who tagged it", job.OwnerUserID, alice.User.ID)
	}
	if !strings.HasPrefix(job.Branch(), "bug-fix/") {
		t.Fatalf("branch = %q, want a bug fix for a Bug", job.Branch())
	}
	if fake.items[7].Fields.State != "Active" || len(fake.comments[7]) != 1 {
		t.Fatalf("work item state %q with %d comments, want Active and the start comment", fake.items[7].Fields.State, len(fake.comments[7]))
	}
	if got := fake.items[7].Fields.Assignee(); got != "alice@contoso.com" {
		t.Fatalf("assigned to %q, want alice, whose job it is", got)
	}
}

func TestAnotherOrganizationsBoardsKeepsItsWorkItemsApart(t *testing.T) {
	boards, _ := newBoards(t)
	boards.Source = AzureBoardsSource("Fabrikam")
	if !IsAzureBoards(boards.Name()) || IsAzureBoards("azure-boardsx") || !IsAzureBoards(AzureBoardsName) {
		t.Fatal("IsAzureBoards")
	}
	store, err := tickets.Open(filepath.Join(t.TempDir(), "tickets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	repos := boards.Routes.Repositories()
	for _, repo := range repos {
		giveProject(t, store, repo)
	}
	// Work item 7 in Machinist's own organization already has its job.
	if _, _, err := store.CreateTicket(t.Context(), tickets.NewTicket{Source: AzureBoardsName, SourceKey: "azure-boards:Platform/7", Title: "Bug 7 at home", Body: "At home.", Repo: "owner/web", Agent: "default"}); err != nil {
		t.Fatal(err)
	}
	invite, _, _ := store.CreateInvite(t.Context(), tickets.UserRoleMember, "", "alice@home.example", "cli")
	alice, err := store.ResolveMicrosoftLogin(t.Context(), tickets.MicrosoftProfile{TenantID: "t", ObjectID: "alice", Email: "alice@home.example"}, invite.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.LinkAccount(t.Context(), tickets.LinkedAccount{UserID: alice.User.ID, Provider: tickets.ProviderAzureDevOps, Organization: "Fabrikam", Subject: "vsid-alice", Email: "Alice@Contoso.com"}); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	poller := &Poller{
		Tracker: boards,
		Rules:   TrackerRules{AllowedUsers: []string{"alice@contoso.com"}, CaseInsensitiveUsers: true, Repositories: repos},
		Intake: &Intake{
			Store: store, DefaultPreset: "default", Repositories: repos,
			Presets: func(name string) (factory.Preset, bool) {
				return factory.Preset{Name: name}, name == "default" || name == "quick"
			},
		},
		Store: store, Interval: time.Minute, MaxJobsPerHour: 10, Log: &log,
		now: func() time.Time { return boardsSince },
	}
	if err := poller.Poll(t.Context()); err != nil {
		t.Fatalf("poll: %v\n%s", err, log.String())
	}
	job, err := store.TicketBySourceKey(t.Context(), "azure-boards:Fabrikam:Platform/7")
	if err != nil {
		t.Fatalf("no job for the other organization's work item 7: %v\n%s", err, log.String())
	}
	if job.Source != "azure-boards:Fabrikam" || job.OwnerUserID != alice.User.ID {
		t.Fatalf("job = %+v", job)
	}
}
