package ship

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/owainlewis/machinist/internal/azdo"
	"github.com/owainlewis/machinist/internal/forge"
)

const azureRepoAPI = "/contoso/P/_apis/git/repositories/api"

// fakeAzureDevOps is a pull request on Azure DevOps, as the merge step and
// OpenPullRequest reach it.
type fakeAzureDevOps struct {
	mu       sync.Mutex
	prs      []map[string]any
	threads  []any
	labels   []map[string]any
	calls    []string
	created  map[string]any
	edited   map[string]any
	comments []string
}

func (f *fakeAzureDevOps) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(data, &body)
	path := r.URL.EscapedPath()
	f.calls = append(f.calls, r.Method+" "+strings.TrimPrefix(path, azureRepoAPI))
	write := func(value any) { _ = json.NewEncoder(w).Encode(value) }
	switch {
	case r.Method == "GET" && path == azureRepoAPI:
		write(map[string]any{"defaultBranch": "refs/heads/main"})
	case r.Method == "GET" && path == azureRepoAPI+"/pullrequests":
		write(map[string]any{"value": f.prs})
	case r.Method == "POST" && path == azureRepoAPI+"/pullrequests":
		f.created = body
		write(map[string]any{"pullRequestId": 12, "status": "active"})
	case r.Method == "PATCH" && strings.HasPrefix(path, azureRepoAPI+"/pullrequests/"):
		f.edited = body
		write(map[string]any{"pullRequestId": 7, "status": "active"})
	case r.Method == "GET" && strings.HasSuffix(path, "/threads"):
		write(map[string]any{"value": f.threads})
	case r.Method == "POST" && strings.HasSuffix(path, "/threads"):
		comments := body["comments"].([]any)
		f.comments = append(f.comments, comments[0].(map[string]any)["content"].(string))
		write(map[string]any{"id": 1})
	case r.Method == "POST" && strings.HasSuffix(path, "/labels"):
		f.labels = append(f.labels, body)
		write(body)
	case r.Method == "DELETE" && strings.Contains(path, "/labels/"):
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, `{"message":"not faked"}`, http.StatusNotFound)
	}
}

func azureFixture(t *testing.T) (*fakeAzureDevOps, *azdo.Client, forge.Repo) {
	t.Helper()
	fake := &fakeAzureDevOps{}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	repo, err := forge.ParseRepo("dev.azure.com/contoso/P/api")
	if err != nil {
		t.Fatal(err)
	}
	return fake, &azdo.Client{BaseURL: server.URL, Credentials: azdo.Token("pat"), HTTP: server.Client()}, repo
}

func TestAzureDevOpsMergeStepPostsTheGateAndTagsThePullRequest(t *testing.T) {
	fake, client, repo := azureFixture(t)
	fake.prs = []map[string]any{{
		"pullRequestId": 7, "status": "active",
		"lastMergeSourceCommit": map[string]any{"commitId": "abc"},
		"labels":                []any{map[string]any{"name": "merge-gate:human-review", "active": true}},
	}}
	fake.threads = []any{
		map[string]any{"comments": []any{map[string]any{"content": "Nice change", "commentType": "text"}}},
		map[string]any{"properties": map[string]any{"CodeReviewThreadType": map[string]any{"$value": "VoteUpdate"}}, "comments": []any{map[string]any{"content": "voted 10", "commentType": "system"}}},
	}
	control := t.TempDir()
	writeJSONFile(t, filepath.Join(control, "merge-gate.json"), map[string]any{"decision": "approve", "risk": "low", "reason": "Small, tested change."})
	err := Merge(t.Context(), MergeOptions{
		Control:       control,
		Branch:        "feature/x",
		AutoMerge:     true,
		WithoutReview: true,
		RequireGate:   true,
		PullRequests:  AzureDevOpsPullRequests{Client: client, Repo: repo},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, _ := os.ReadFile(filepath.Join(control, "result.md"))
	if !strings.Contains(string(result), "https://dev.azure.com/contoso/P/_git/api/pullrequest/7") {
		t.Fatalf("result.md = %s", result)
	}
	shipped, _ := os.ReadFile(filepath.Join(control, "ship.json"))
	if !strings.Contains(string(shipped), `"abc"`) {
		t.Fatalf("ship.json = %s, want the head commit", shipped)
	}
	if len(fake.comments) != 1 || !strings.Contains(fake.comments[0], "Merge Gate") {
		t.Fatalf("comments = %q", fake.comments)
	}
	if len(fake.labels) != 1 {
		t.Fatalf("labels added = %v", fake.labels)
	}
	removed := false
	for _, call := range fake.calls {
		if strings.HasPrefix(call, "DELETE /pullRequests/7/labels/merge-gate:human-review") {
			removed = true
		}
	}
	if !removed {
		t.Fatalf("the stale gate label was not removed: %v", fake.calls)
	}
}

func TestAzureDevOpsForBranchWithNoPullRequest(t *testing.T) {
	_, client, repo := azureFixture(t)
	_, found, err := AzureDevOpsPullRequests{Client: client, Repo: repo}.ForBranch(t.Context(), "feature/x")
	if err != nil || found {
		t.Fatalf("found = %v, err = %v", found, err)
	}
}

func TestOpenPullRequestOpensIntoTheDefaultBranch(t *testing.T) {
	fake, client, repo := azureFixture(t)
	address, opened, err := OpenPullRequest(t.Context(), client, repo, "feature/x", "", "Add a thing", "Summary")
	if err != nil || !opened || address != "https://dev.azure.com/contoso/P/_git/api/pullrequest/12" {
		t.Fatalf("address = %q, opened = %v, err = %v", address, opened, err)
	}
	if fake.created["sourceRefName"] != "refs/heads/feature/x" || fake.created["targetRefName"] != "refs/heads/main" || fake.created["title"] != "Add a thing" || fake.created["isDraft"] != false {
		t.Fatalf("created = %v", fake.created)
	}
}

func TestOpenPullRequestUpdatesTheOneThatIsOpen(t *testing.T) {
	fake, client, repo := azureFixture(t)
	fake.prs = []map[string]any{{"pullRequestId": 7, "status": "active"}}
	address, opened, err := OpenPullRequest(t.Context(), client, repo, "feature/x", "release", "New title", "New body")
	if err != nil || opened || address != "https://dev.azure.com/contoso/P/_git/api/pullrequest/7" {
		t.Fatalf("address = %q, opened = %v, err = %v", address, opened, err)
	}
	if fake.created != nil || fake.edited["title"] != "New title" || fake.edited["description"] != "New body" {
		t.Fatalf("created = %v, edited = %v", fake.created, fake.edited)
	}
}

func writeJSONFile(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
