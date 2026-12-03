package controlplane

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/tickets"
)

func decodeProject(t *testing.T, body []byte) projectView {
	t.Helper()
	var view projectView
	if err := json.Unmarshal(body, &view); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return view
}

// connectBare connects repos with no project, so a test can make one.
func (f *fixture) connectBare(repos ...string) {
	f.server.intake.Repositories = repos
}

func TestProjectsAreMadeForAConnectedRepositoryOnce(t *testing.T) {
	f := newFixture(t)
	f.connectBare("owner/web", "owner/api")

	response, body := f.call(t, http.MethodPost, "/api/v1/projects", f.token, map[string]string{"name": " Web app ", "repo": "OWNER/WEB", "description": "The storefront"})
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}
	web := decodeProject(t, body)
	if web.ID != "web-app" || web.Name != "Web app" || web.Repo != "owner/web" || web.Description != "The storefront" || web.CreatedBy != "runner-1" || web.ActiveJobs != 0 {
		t.Fatalf("project = %+v", web)
	}

	for name, test := range map[string]struct {
		body map[string]string
		want int
		text string
	}{
		"same repository":      {map[string]string{"name": "Other", "repo": "owner/web"}, http.StatusConflict, `owner/web already belongs to project`},
		"not connected":        {map[string]string{"name": "Gone", "repo": "owner/gone"}, http.StatusBadRequest, "not connected"},
		"no repository":        {map[string]string{"name": "Nothing"}, http.StatusBadRequest, "repo is required"},
		"no name":              {map[string]string{"name": "  ", "repo": "owner/api"}, http.StatusBadRequest, "name is required"},
		"name too long":        {map[string]string{"name": strings.Repeat("n", maxProjectNameRunes+1), "repo": "owner/api"}, http.StatusBadRequest, "name is longer"},
		"description too long": {map[string]string{"name": "API", "repo": "owner/api", "description": strings.Repeat("d", maxProjectDescriptionRunes+1)}, http.StatusBadRequest, "description is longer"},
	} {
		t.Run(name, func(t *testing.T) {
			response, body := f.call(t, http.MethodPost, "/api/v1/projects", f.token, test.body)
			if response.StatusCode != test.want || !strings.Contains(string(body), test.text) {
				t.Fatalf("status = %d, want %d with %q: %s", response.StatusCode, test.want, test.text, body)
			}
		})
	}

	// A second project with the same name gets the next free ID.
	response, body = f.call(t, http.MethodPost, "/api/v1/projects", f.token, map[string]string{"name": "Web app", "repo": "owner/api"})
	if response.StatusCode != http.StatusCreated || decodeProject(t, body).ID != "web-app-2" {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}

	response, body = f.call(t, http.MethodGet, "/api/v1/projects", f.token, nil)
	var listed struct {
		Projects []projectView `json:"projects"`
	}
	if err := json.Unmarshal(body, &listed); err != nil || response.StatusCode != http.StatusOK || len(listed.Projects) != 2 {
		t.Fatalf("status = %d, projects = %s", response.StatusCode, body)
	}
	if response, _ := f.call(t, http.MethodGet, "/api/v1/projects/missing", f.token, nil); response.StatusCode != http.StatusNotFound {
		t.Fatalf("missing project status = %d", response.StatusCode)
	}
}

func TestAProjectIsRenamedButKeepsItsIDAndRepository(t *testing.T) {
	f := newFixture(t)
	f.connect(t)
	project := f.project(t, "owner/repo")

	response, body := f.call(t, http.MethodPatch, "/api/v1/projects/"+project.ID, f.token, map[string]string{"name": "Renamed", "description": "Now described"})
	updated := decodeProject(t, body)
	if response.StatusCode != http.StatusOK || updated.ID != project.ID || updated.Name != "Renamed" || updated.Description != "Now described" || updated.Repo != "owner/repo" {
		t.Fatalf("status = %d, project = %+v", response.StatusCode, updated)
	}
	// Sending the same repository back is fine; a different one is not.
	if response, body := f.call(t, http.MethodPatch, "/api/v1/projects/"+project.ID, f.token, map[string]string{"name": "Again", "repo": "Owner/Repo"}); response.StatusCode != http.StatusOK {
		t.Fatalf("same repo: status = %d: %s", response.StatusCode, body)
	}
	if response, body := f.call(t, http.MethodPatch, "/api/v1/projects/"+project.ID, f.token, map[string]string{"name": "Again", "repo": "owner/other"}); response.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "cannot change") {
		t.Fatalf("other repo: status = %d: %s", response.StatusCode, body)
	}
	if response, _ := f.call(t, http.MethodPatch, "/api/v1/projects/missing", f.token, map[string]string{"name": "X"}); response.StatusCode != http.StatusNotFound {
		t.Fatalf("missing: status = %d", response.StatusCode)
	}
}

func TestJobsCarryTheirProjectAndAreListedByIt(t *testing.T) {
	f := newFixture(t)
	f.connect(t)
	project := f.project(t, "owner/repo")

	// The run API takes a project instead of vars.repo.
	response, body := f.call(t, http.MethodPost, "/machinist/run", f.token, map[string]any{"key": "by-project", "project": project.ID, "prompt": "Do it"})
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}
	started := decodeJob(t, body)
	if started.Project != project.ID || started.Vars["repo"] != "owner/repo" {
		t.Fatalf("job = %+v", started)
	}
	// Without a project, a repository that has none is refused.
	f.connectBare("owner/repo", "owner/bare")
	response, body = f.call(t, http.MethodPost, "/machinist/run", f.token, map[string]any{"key": "bare", "vars": map[string]string{"repo": "owner/bare"}, "prompt": "Do it"})
	if response.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "owner/bare has no project") {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}

	// MCP run_job takes a project too.
	result := f.mcpTool(t, f.token, "run_job", map[string]any{"project": project.ID, "prompt": "From MCP"})
	if result.IsError {
		t.Fatalf("run_job: %s", result.Content[0].Text)
	}
	if result := f.mcpTool(t, f.token, "run_job", map[string]any{"prompt": "Nowhere"}); !result.IsError || !strings.Contains(result.Content[0].Text, "project") {
		t.Fatalf("run_job without a project = %+v", result)
	}

	other := giveProject(t, f.store, "owner/bare")
	if response, body := f.call(t, http.MethodPost, "/machinist/run", f.token, map[string]any{"key": "other", "project": other.ID, "prompt": "Elsewhere"}); response.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}

	response, body = f.call(t, http.MethodGet, "/api/v1/tickets?project="+project.ID, f.token, nil)
	var page tickets.TicketPage
	if err := json.Unmarshal(body, &page); err != nil || response.StatusCode != http.StatusOK || page.Total != 2 || len(page.Tickets) != 2 {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}
	for _, ticket := range page.Tickets {
		if ticket.ProjectID != project.ID {
			t.Fatalf("listed = %+v", page.Tickets)
		}
	}

	response, body = f.call(t, http.MethodGet, "/api/v1/projects/"+project.ID, f.token, nil)
	if view := decodeProject(t, body); response.StatusCode != http.StatusOK || view.ActiveJobs != 2 {
		t.Fatalf("status = %d, project = %+v", response.StatusCode, view)
	}
}

func TestAProjectIsDeletedOnlyOnceNothingStartsJobsInIt(t *testing.T) {
	f := newFixture(t)
	f.connect(t)
	project := f.project(t, "owner/repo")
	started := f.run(t, "busy")

	if response, body := f.call(t, http.MethodDelete, "/api/v1/projects/"+project.ID, f.token, nil); response.StatusCode != http.StatusConflict || !strings.Contains(string(body), "1 active job;") {
		t.Fatalf("with an active job: status = %d: %s", response.StatusCode, body)
	}
	if _, err := f.store.Cancel(t.Context(), started.ID, "alice"); err != nil {
		t.Fatal(err)
	}

	if response, body := f.call(t, http.MethodPost, "/api/v1/automations", f.token, map[string]any{"name": "nightly", "repo": "owner/repo", "pipeline": "default", "prompt": "Audit"}); response.StatusCode != http.StatusCreated {
		t.Fatalf("automation: status = %d: %s", response.StatusCode, body)
	}
	if response, body := f.call(t, http.MethodDelete, "/api/v1/projects/"+project.ID, f.token, nil); response.StatusCode != http.StatusConflict || !strings.Contains(string(body), "automation nightly") {
		t.Fatalf("with an automation: status = %d: %s", response.StatusCode, body)
	}
	if response, body := f.call(t, http.MethodDelete, "/api/v1/automations/nightly", f.token, nil); response.StatusCode >= 300 {
		t.Fatalf("delete automation: status = %d: %s", response.StatusCode, body)
	}

	if response, body := f.call(t, http.MethodDelete, "/api/v1/projects/"+project.ID, f.token, nil); response.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}
	// The ended job keeps its project, and the repository takes no new jobs
	// until it has a project again.
	if ticket, err := f.store.Ticket(t.Context(), started.ID); err != nil || ticket.ProjectID != project.ID {
		t.Fatalf("ticket = %+v, err = %v", ticket, err)
	}
	if response, body := f.call(t, http.MethodPost, "/machinist/run", f.token, runRequest("after")); response.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "has no project") {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}
	// An automation cannot be saved for a repository with no project.
	if response, body := f.call(t, http.MethodPost, "/api/v1/automations", f.token, map[string]any{"name": "later", "repo": "owner/repo", "pipeline": "default", "prompt": "Audit"}); response.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "has no project") {
		t.Fatalf("automation without project: status = %d: %s", response.StatusCode, body)
	}
}

func TestProjectRoutesFollowTokenScopes(t *testing.T) {
	f := newFixture(t)
	f.connectBare("owner/repo", "owner/run")
	project := f.project(t, "owner/repo")
	readToken := f.newScopedToken(t, "watcher", tickets.ScopeRead)
	runToken := f.newScopedToken(t, "grokbot", tickets.ScopeRun)
	for _, test := range []struct {
		name, method, path, token string
		body                      any
		want                      int
	}{
		{"read lists", http.MethodGet, "/api/v1/projects", readToken, nil, http.StatusOK},
		{"read gets", http.MethodGet, "/api/v1/projects/" + project.ID, readToken, nil, http.StatusOK},
		{"read cannot create", http.MethodPost, "/api/v1/projects", readToken, map[string]string{"name": "R", "repo": "owner/run"}, http.StatusForbidden},
		{"read cannot rename", http.MethodPatch, "/api/v1/projects/" + project.ID, readToken, map[string]string{"name": "R"}, http.StatusForbidden},
		{"run creates", http.MethodPost, "/api/v1/projects", runToken, map[string]string{"name": "Run", "repo": "owner/run"}, http.StatusCreated},
		{"run renames", http.MethodPatch, "/api/v1/projects/" + project.ID, runToken, map[string]string{"name": "Renamed"}, http.StatusOK},
		{"run cannot delete", http.MethodDelete, "/api/v1/projects/" + project.ID, runToken, nil, http.StatusForbidden},
		{"no token", http.MethodGet, "/api/v1/projects", "", nil, http.StatusUnauthorized},
	} {
		t.Run(test.name, func(t *testing.T) {
			response, body := f.call(t, test.method, test.path, test.token, test.body)
			if response.StatusCode != test.want {
				t.Fatalf("status = %d, want %d: %s", response.StatusCode, test.want, body)
			}
		})
	}
}
