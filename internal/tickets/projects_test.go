package tickets

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectIDsAreMadeFromNames(t *testing.T) {
	for name, want := range map[string]string{
		"Inventory App":          "inventory-app",
		"  web / API  v2 ":       "web-api-v2",
		"Café":                   "caf",
		"!!!":                    "project",
		strings.Repeat("a", 100): strings.Repeat("a", maxProjectIDLength),
	} {
		if got := ProjectID(name); got != want {
			t.Errorf("ProjectID(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestProjectsAreMadeRenamedAndDeleted(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()

	project, err := store.CreateProject(ctx, NewProject{Name: " Inventory App ", Repo: "owner/inventory", Description: " Stock ", CreatedBy: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if project.ID != "inventory-app" || project.Name != "Inventory App" || project.Repo != "owner/inventory" || project.Description != "Stock" || project.CreatedBy != "alice" || project.CreatedAt.IsZero() {
		t.Fatalf("project = %+v", project)
	}

	// The same name on another repository gets the next free ID.
	second, err := store.CreateProject(ctx, NewProject{Name: "Inventory App", Repo: "owner/inventory-v2"})
	if err != nil || second.ID != "inventory-app-2" {
		t.Fatalf("second = %+v, err = %v", second, err)
	}

	// A repository belongs to at most one project, whatever its case.
	if _, err := store.CreateProject(ctx, NewProject{Name: "Again", Repo: "Owner/Inventory"}); !errors.Is(err, ErrProjectExists) {
		t.Fatalf("second project on one repository: err = %v, want ErrProjectExists", err)
	}
	if found, err := store.ProjectForRepo(ctx, "OWNER/INVENTORY"); err != nil || found.ID != project.ID {
		t.Fatalf("ProjectForRepo = %+v, err = %v", found, err)
	}

	renamed, err := store.UpdateProject(ctx, project.ID, "Stock", "", "")
	if err != nil || renamed.ID != project.ID || renamed.Name != "Stock" || renamed.Description != "" || renamed.Repo != project.Repo {
		t.Fatalf("renamed = %+v, err = %v", renamed, err)
	}
	projects, err := store.Projects(ctx)
	if err != nil || len(projects) != 2 || projects[0].Name != "Inventory App" || projects[1].Name != "Stock" {
		t.Fatalf("projects = %+v, err = %v", projects, err)
	}

	if err := store.DeleteProject(ctx, project.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Project(ctx, project.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted project: err = %v", err)
	}
	if err := store.DeleteProject(ctx, project.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete twice: err = %v", err)
	}
	if _, err := store.UpdateProject(ctx, project.ID, "x", "", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update deleted: err = %v", err)
	}
}

func TestProjectsNeedANameAndARepository(t *testing.T) {
	store := openStore(t)
	if _, err := store.CreateProject(t.Context(), NewProject{Name: " ", Repo: "owner/repo"}); err == nil {
		t.Fatal("project without a name was made")
	}
	if _, err := store.CreateProject(t.Context(), NewProject{Name: "Web"}); err == nil {
		t.Fatal("project without a repository was made")
	}
}

func TestJobsAreListedAndCountedByProject(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	web, err := store.CreateProject(ctx, NewProject{Name: "Web", Repo: "owner/repo"})
	if err != nil {
		t.Fatal(err)
	}
	inWeb := request("project:web")
	inWeb.ProjectID = web.ID
	ticket, _, err := store.CreateTicket(ctx, inWeb)
	if err != nil || ticket.ProjectID != web.ID {
		t.Fatalf("ticket = %+v, err = %v", ticket, err)
	}
	other := request("project:other")
	other.ProjectID = "other"
	if _, _, err := store.CreateTicket(ctx, other); err != nil {
		t.Fatal(err)
	}

	page, err := store.ListTicketsPage(ctx, TicketFilter{ProjectID: web.ID})
	if err != nil || page.Total != 1 || page.Tickets[0].ID != ticket.ID || page.Counts.Queued != 1 {
		t.Fatalf("page = %+v, err = %v", page, err)
	}
	if active, err := store.ActiveTicketsInProject(ctx, web.ID); err != nil || active != 1 {
		t.Fatalf("active = %d, err = %v", active, err)
	}
	if _, _, err := store.Apply(ctx, ticket.ID, StateWorking, Transition{State: StateCancelled}); err != nil {
		t.Fatal(err)
	}
	if active, err := store.ActiveTicketsInProject(ctx, web.ID); err != nil || active != 0 {
		t.Fatalf("active after cancel = %d, err = %v", active, err)
	}
}

func TestOpenGivesExistingJobsAndAutomationsAProject(t *testing.T) {
	if os.Getenv("TEST_POSTGRES_URL") != "" {
		t.Skip("reopens a SQLite file")
	}
	path := filepath.Join(t.TempDir(), "tickets.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	// Work from before projects existed has no project.
	old, _, err := store.CreateTicket(ctx, request("before-projects"))
	if err != nil || old.ProjectID != "" {
		t.Fatalf("old = %+v, err = %v", old, err)
	}
	if _, err := store.CreateAutomation(ctx, Automation{Name: "nightly", Repo: "owner/tools", Pipeline: "default", Prompt: "Tidy"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	for range 2 { // Opening again changes nothing more.
		store, err = Open(path)
		if err != nil {
			t.Fatal(err)
		}
		projects, err := store.Projects(ctx)
		if err != nil || len(projects) != 2 {
			t.Fatalf("projects = %+v, err = %v", projects, err)
		}
		if projects[0].Repo != "owner/repo" || projects[0].ID != "repo" || projects[0].CreatedBy != ProjectCreatedByUpgrade || projects[1].Repo != "owner/tools" {
			t.Fatalf("projects = %+v", projects)
		}
		ticket, err := store.Ticket(ctx, old.ID)
		if err != nil || ticket.ProjectID != "repo" {
			t.Fatalf("ticket = %+v, err = %v", ticket, err)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOpenRenamesTheOldRepositoryList(t *testing.T) {
	if os.Getenv("TEST_POSTGRES_URL") != "" {
		t.Skip("builds a SQLite file from before")
	}
	path := filepath.Join(t.TempDir(), "tickets.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`CREATE TABLE projects (repo TEXT PRIMARY KEY COLLATE NOCASE, added_by TEXT NOT NULL, added_at TEXT NOT NULL)`,
		`CREATE UNIQUE INDEX idx_projects_repo_lower ON projects(LOWER(repo))`,
		`INSERT INTO projects VALUES ('owner/web', 'alice', '2026-01-02T03:04:05.000000000Z')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	repositories, err := store.Repositories(t.Context())
	if err != nil || len(repositories) != 1 || repositories[0].Repo != "owner/web" || repositories[0].AddedBy != "alice" {
		t.Fatalf("repositories = %+v, err = %v", repositories, err)
	}
	// Connecting a repository makes no project; projects start empty.
	if projects, err := store.Projects(t.Context()); err != nil || len(projects) != 0 {
		t.Fatalf("projects = %+v, err = %v", projects, err)
	}
	if err := store.AddRepository(t.Context(), "OWNER/WEB", "bob"); err != nil {
		t.Fatal(err)
	}
	if repositories, _ := store.Repositories(t.Context()); len(repositories) != 1 {
		t.Fatalf("case-insensitive uniqueness lost: %+v", repositories)
	}
}
