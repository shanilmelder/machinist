package ship

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/owainlewis/machinist/internal/azdo"
	"github.com/owainlewis/machinist/internal/forge"
	"github.com/owainlewis/machinist/internal/protocol"
)

// fakeAzureBoards is project Platform of organization contoso, with an Agile
// process. Work item 7 is open, titled as the plan's first task.
type fakeAzureBoards struct {
	mu       sync.Mutex
	types    []map[string]any
	items    map[int]*azdo.WorkItem
	created  map[int]azdo.JSONPatch
	patched  map[int][]azdo.JSONPatch
	queries  []string
	markdown bool // the organization takes Markdown descriptions
	nextID   int
}

var (
	createPath = regexp.MustCompile(`^/contoso/Platform/_apis/wit/workitems/\$(.+)$`)
	patchPath  = regexp.MustCompile(`^/contoso/_apis/wit/workitems/(\d+)$`)
)

func newFakeAzureBoards(t *testing.T) (*fakeAzureBoards, *azdo.Client) {
	t.Helper()
	open := &azdo.WorkItem{ID: 7, Rev: 2}
	open.Fields.Title, open.Fields.State, open.Fields.Type = "Add the users table", "Active", "User Story"
	closed := &azdo.WorkItem{ID: 8, Rev: 1}
	closed.Fields.Title, closed.Fields.State, closed.Fields.Type = "Add login", "Closed", "User Story"
	fake := &fakeAzureBoards{
		types: []map[string]any{
			{"name": "Bug"}, {"name": "Issue"}, {"name": "Task"}, {"name": "User Story"}, {"name": "Product Backlog Item", "isDisabled": true},
		},
		items:    map[int]*azdo.WorkItem{7: open, 8: closed},
		created:  map[int]azdo.JSONPatch{},
		patched:  map[int][]azdo.JSONPatch{},
		markdown: true,
		nextID:   100,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		reply := func(value any) { _ = json.NewEncoder(w).Encode(value) }
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/contoso/Platform/_apis/wit/workitemtypes":
			reply(map[string]any{"value": fake.types})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/contoso/Platform/_apis/wit/workitemtypes/") && strings.HasSuffix(r.URL.Path, "/states"):
			reply(map[string]any{"value": []map[string]string{
				{"name": "New", "category": "Proposed"}, {"name": "Active", "category": "InProgress"},
				{"name": "Resolved", "category": "Resolved"}, {"name": "Closed", "category": "Completed"},
			}})
		case r.Method == http.MethodPost && r.URL.Path == "/contoso/Platform/_apis/wit/wiql":
			var query struct{ Query string }
			_ = json.Unmarshal(body, &query)
			fake.queries = append(fake.queries, query.Query)
			reply(map[string]any{"workItems": []map[string]int{{"id": 7}, {"id": 8}}})
		case r.Method == http.MethodPost && r.URL.Path == "/contoso/_apis/wit/workitemsbatch":
			reply(map[string]any{"value": []*azdo.WorkItem{fake.items[7], fake.items[8]}})
		case r.Method == http.MethodPost && createPath.MatchString(r.URL.Path):
			if r.Header.Get("Content-Type") != "application/json-patch+json" {
				t.Errorf("create content type = %q", r.Header.Get("Content-Type"))
			}
			var patch azdo.JSONPatch
			_ = json.Unmarshal(body, &patch)
			if !fake.markdown && strings.Contains(string(body), "multilineFieldsFormat") {
				w.WriteHeader(http.StatusBadRequest)
				reply(map[string]string{"message": "TF401320: The multilineFieldsFormat path is not supported."})
				return
			}
			fake.nextID++
			item := &azdo.WorkItem{ID: fake.nextID, Rev: 1}
			item.Fields.Type = createPath.FindStringSubmatch(r.URL.Path)[1]
			fake.items[item.ID], fake.created[item.ID] = item, patch
			reply(item)
		case r.Method == http.MethodPatch && patchPath.MatchString(r.URL.Path):
			id, _ := strconv.Atoi(patchPath.FindStringSubmatch(r.URL.Path)[1])
			var patch azdo.JSONPatch
			_ = json.Unmarshal(body, &patch)
			fake.patched[id] = append(fake.patched[id], patch)
			item := fake.items[id]
			item.Rev++
			reply(item)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	client := azdo.New(azdo.PAT("pat"))
	client.BaseURL = server.URL
	return fake, client
}

// planControl is a control directory with an approved three-task plan, from
// a job that came from work item 5.
func planControl(t *testing.T) string {
	t.Helper()
	control := t.TempDir()
	plan := "# Plan\n\n## 1. Add the users table\nBlocked by: none\n\nMake the table.\n\n" +
		"## 2. Add sign-up\nBlocked by: 1\n\nA form.\n\n" +
		"## 3. Add login\nBlocked by: 1, 2\n\nA page.\n"
	if err := os.WriteFile(filepath.Join(control, PlanFile), []byte(plan), 0o600); err != nil {
		t.Fatal(err)
	}
	prompt := "Build accounts.\n\nFrom https://dev.azure.com/contoso/Platform/_workitems/edit/5\n"
	if err := os.WriteFile(filepath.Join(control, "prompt.md"), []byte(prompt), 0o600); err != nil {
		t.Fatal(err)
	}
	return control
}

func relations(patch azdo.JSONPatch) []string {
	var links []string
	for _, op := range patch {
		if op.Path != "/relations/-" {
			continue
		}
		value := op.Value.(map[string]any)
		url := value["url"].(string)
		links = append(links, value["rel"].(string)+" "+url[strings.LastIndex(url, "/")+1:])
	}
	return links
}

func field(patch azdo.JSONPatch, path string) string {
	for _, op := range patch {
		if op.Path == path {
			text, _ := op.Value.(string)
			return text
		}
	}
	return ""
}

func TestAPlanIsFiledAsWorkItemsThatWaitOnEachOther(t *testing.T) {
	fake, client := newFakeAzureBoards(t)
	control := planControl(t)
	output := filepath.Join(t.TempDir(), "output")
	var log bytes.Buffer
	err := FileWorkItems(t.Context(), FileWorkItemsOptions{
		Control:  control,
		Repo:     forge.Repo{Provider: forge.AzureDevOps, Owner: "contoso", Project: "Platform", Name: "api"},
		Client:   client,
		JobID:    "tkt_1",
		Output:   output,
		Template: &IssueTemplate{Path: "prompts/feature.md", Labels: []string{"enhancement", "Machinist"}, Assignees: []string{"octocat"}},
		Label:    "machinist",
		Log:      &log,
	})
	if err != nil {
		t.Fatalf("file: %v\n%s", err, log.String())
	}

	// Task 1 is the open work item 7; tasks 2 and 3 are filed as User Stories,
	// the Agile process's type for product work. Work item 8 is closed, so
	// task 3 does not keep it.
	if len(fake.created) != 2 || fake.items[101].Fields.Type != "User Story" || fake.items[102].Fields.Type != "User Story" {
		t.Fatalf("created = %+v\nlog:\n%s", fake.created, log.String())
	}
	signUp, login := fake.created[101], fake.created[102]
	if field(signUp, "/fields/System.Title") != "Add sign-up" || field(signUp, "/multilineFieldsFormat/System.Description") != "Markdown" {
		t.Fatalf("sign-up = %+v", signUp)
	}
	if text := field(signUp, "/fields/System.Description"); !strings.HasPrefix(text, "A form.") || !strings.Contains(text, "Waits on #7. Machinist starts this once it is done.") ||
		!strings.Contains(text, "Part of #5.") || !strings.Contains(text, "job tkt_1") {
		t.Fatalf("sign-up's description = %q", text)
	}
	// The trigger tag would start it early, so it stays off.
	if tags := field(signUp, "/fields/System.Tags"); tags != "enhancement" {
		t.Fatalf("tags = %q", tags)
	}
	if got := strings.Join(relations(signUp), ", "); got != azdo.LinkPredecessor+" 7, "+azdo.LinkParent+" 5" {
		t.Fatalf("sign-up's links = %s", got)
	}
	if got := strings.Join(relations(login), ", "); got != azdo.LinkPredecessor+" 7, "+azdo.LinkPredecessor+" 101, "+azdo.LinkParent+" 5" {
		t.Fatalf("login's links = %s", got)
	}
	// Work item 7 was already open: it gains the parent link, at its revision.
	if len(fake.patched[7]) != 1 || strings.Join(relations(fake.patched[7][0]), "") != azdo.LinkParent+" 5" || fake.patched[7][0][0].Path != "/rev" {
		t.Fatalf("work item 7 patches = %+v", fake.patched[7])
	}
	if !strings.Contains(fake.queries[0], "[System.Title] IN ('Add the users table', 'Add sign-up', 'Add login')") {
		t.Fatalf("query = %s", fake.queries[0])
	}

	written, err := os.ReadFile(output)
	if err != nil || strings.TrimSpace(string(written)) != "filed_issues=7 101<7 102<7,101" {
		t.Fatalf("output = %q, %v", written, err)
	}
	result, err := os.ReadFile(filepath.Join(control, "result.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"## Plan filed as work items",
		"- [ ] [User Story 7](https://dev.azure.com/contoso/Platform/_workitems/edit/7) Add the users table (already open)",
		"- [ ] [User Story 102](https://dev.azure.com/contoso/Platform/_workitems/edit/102) Add login (waits on 7, 101)",
		"Machinist starts 7 now",
	} {
		if !strings.Contains(string(result), want) {
			t.Fatalf("result.md lacks %q:\n%s", want, result)
		}
	}
	if !strings.Contains(log.String(), "Leaving prompts/feature.md's assignees off") {
		t.Fatalf("log = %s", log.String())
	}
}

func TestWorkItemsGetHTMLWhereMarkdownIsNotTaken(t *testing.T) {
	fake, client := newFakeAzureBoards(t)
	fake.markdown = false
	err := FileWorkItems(t.Context(), FileWorkItemsOptions{
		Control: planControl(t),
		Repo:    forge.Repo{Provider: forge.AzureDevOps, Owner: "contoso", Project: "Platform", Name: "api"},
		Client:  client,
		Type:    "issue",
	})
	if err != nil {
		t.Fatal(err)
	}
	signUp := fake.created[101]
	if field(signUp, "/multilineFieldsFormat/System.Description") != "" || fake.items[101].Fields.Type != "Issue" {
		t.Fatalf("sign-up = %+v, type %q", signUp, fake.items[101].Fields.Type)
	}
	if text := field(signUp, "/fields/System.Description"); !strings.HasPrefix(text, "<p>A form.</p><p>Waits on #") {
		t.Fatalf("description = %q", text)
	}
}

func TestAWorkItemTypeTheProjectLacksIsRefused(t *testing.T) {
	fake, client := newFakeAzureBoards(t)
	err := FileWorkItems(t.Context(), FileWorkItemsOptions{
		Control: planControl(t),
		Repo:    forge.Repo{Provider: forge.AzureDevOps, Owner: "contoso", Project: "Platform", Name: "api"},
		Client:  client,
		Type:    "Product Backlog Item",
	})
	if err == nil || !strings.Contains(err.Error(), `project Platform has no work item type "Product Backlog Item"; it has Bug, Issue, Task, User Story`) {
		t.Fatalf("err = %v", err)
	}
	if len(fake.created) != 0 {
		t.Fatalf("filed %+v", fake.created)
	}
}

// A task that waits on work items from before the plan, such as another
// plan's, links them as predecessors, says so, and hands them to Machinist
// with the plan's own, so its work item starts only once they are done.
func TestATaskCanWaitOnWorkItemsFromBeforeThePlan(t *testing.T) {
	fake, client := newFakeAzureBoards(t)
	control := t.TempDir()
	plan := "# Plan\n\n## 1. Add the notification module\nBlocked by: none\nWaits on: #16674, #16679\n\nOn the skeleton.\n\n" +
		"## 2. Send the invite email\nBlocked by: 1\nWaits on: #16687\n\nAn email.\n"
	if err := os.WriteFile(filepath.Join(control, PlanFile), []byte(plan), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(control, "prompt.md"), []byte("Notifications.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "output")
	var log bytes.Buffer
	if err := FileWorkItems(t.Context(), FileWorkItemsOptions{
		Control: control,
		Repo:    forge.Repo{Provider: forge.AzureDevOps, Owner: "contoso", Project: "Platform", Name: "api"},
		Client:  client, Output: output, Log: &log,
	}); err != nil {
		t.Fatalf("file: %v\n%s", err, log.String())
	}
	module, email := fake.created[101], fake.created[102]
	if got := strings.Join(relations(module), ", "); got != azdo.LinkPredecessor+" 16674, "+azdo.LinkPredecessor+" 16679" {
		t.Fatalf("module's links = %s", got)
	}
	if got := strings.Join(relations(email), ", "); got != azdo.LinkPredecessor+" 101, "+azdo.LinkPredecessor+" 16687" {
		t.Fatalf("email's links = %s", got)
	}
	if text := field(module, "/fields/System.Description"); !strings.Contains(text, "Waits on #16674, #16679. Machinist starts this once they are done.") {
		t.Fatalf("module's description = %q", text)
	}
	written, err := os.ReadFile(output)
	if err != nil || strings.TrimSpace(string(written)) != "filed_issues=101<16674,16679 102<101,16687" {
		t.Fatalf("output = %q, %v", written, err)
	}
	if _, err := protocol.ParseFiledIssues("101<16674,16679 102<101,16687"); err != nil {
		t.Fatalf("Machinist would not take the list: %v", err)
	}
}
