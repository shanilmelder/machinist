package sources

import (
	"errors"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/tickets"
)

// newProjectIntake is an intake with two connected repositories, where only
// owner/repo has a project.
func newProjectIntake(t *testing.T) *Intake {
	t.Helper()
	intake, _ := newIntake(t)
	intake.Repositories = []string{"owner/repo", "owner/bare"}
	intake.Presets = func(name string) (factory.Preset, bool) {
		return factory.Preset{Name: name}, name == "default"
	}
	return intake
}

func TestEveryJobBelongsToAProject(t *testing.T) {
	intake := newProjectIntake(t)
	ctx := t.Context()
	project, err := intake.Store.ProjectForRepo(ctx, "owner/repo")
	if err != nil {
		t.Fatal(err)
	}

	// Named by project alone, the job works on the project's repository.
	byProject, created, err := intake.Run(ctx, RunRequest{Key: "by-project", Project: project.ID, Prompt: "Do it"}, "alice")
	if err != nil || !created || byProject.ProjectID != project.ID || byProject.Repo != "owner/repo" {
		t.Fatalf("by project = %+v, %v, %v", byProject, created, err)
	}

	// Named by repository, in any case, the job joins the repository's project.
	byRepo, created, err := intake.Run(ctx, RunRequest{Key: "by-repo", Vars: map[string]string{"repo": "OWNER/REPO"}, Prompt: "Do it"}, "alice")
	if err != nil || !created || byRepo.ProjectID != project.ID || byRepo.Repo != "owner/repo" {
		t.Fatalf("by repo = %+v, %v, %v", byRepo, created, err)
	}

	// Both, when they agree.
	if both, _, err := intake.Run(ctx, RunRequest{Key: "both", Project: project.ID, Vars: map[string]string{"repo": "owner/repo"}, Prompt: "Do it"}, "alice"); err != nil || both.ProjectID != project.ID {
		t.Fatalf("both = %+v, %v", both, err)
	}

	// From a tracker or the assign API too.
	assigned, _, err := intake.Assign(ctx, AssignRequest{RequestID: "assign", Project: project.ID, Title: "T", Body: "B"}, "alice")
	if err != nil || assigned.ProjectID != project.ID || assigned.Repo != "owner/repo" {
		t.Fatalf("assigned = %+v, %v", assigned, err)
	}

	// A child job joins its parent's project through the same repository.
	child, _, err := intake.Trigger(ctx, TriggerRequest{Key: "trigger:child", Preset: "default", Repo: byRepo.Repo, Prompt: "Follow up", ParentTicketID: byRepo.ID})
	if err != nil || child.ProjectID != project.ID {
		t.Fatalf("child = %+v, %v", child, err)
	}
}

func TestAJobWithoutAProjectIsRefused(t *testing.T) {
	intake := newProjectIntake(t)
	ctx := t.Context()
	project, err := intake.Store.ProjectForRepo(ctx, "owner/repo")
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		request RunRequest
		want    string
	}{
		"nothing named":         {RunRequest{Key: "a", Prompt: "Do it"}, "project is required"},
		"repository no project": {RunRequest{Key: "b", Vars: map[string]string{"repo": "owner/bare"}, Prompt: "Do it"}, "owner/bare has no project; create one for it first"},
		"unknown project":       {RunRequest{Key: "c", Project: "nope", Prompt: "Do it"}, `project "nope" does not exist`},
		"project and other repo": {
			RunRequest{Key: "d", Project: project.ID, Vars: map[string]string{"repo": "owner/bare"}, Prompt: "Do it"},
			`project "owner-repo" works on owner/repo, not owner/bare`,
		},
		"repository not connected": {RunRequest{Key: "e", Vars: map[string]string{"repo": "owner/gone"}, Prompt: "Do it"}, `repository "owner/gone" is not connected`},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := intake.Run(ctx, test.request, "alice")
			if !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("err = %v, want %q", err, test.want)
			}
		})
	}
	if listed, err := intake.Store.ListTickets(ctx, tickets.TicketFilter{}); err != nil || len(listed) != 0 {
		t.Fatalf("tickets = %+v, err = %v", listed, err)
	}
}

func TestAProjectWhoseRepositoryIsDisconnectedTakesNoJobs(t *testing.T) {
	intake := newProjectIntake(t)
	ctx := t.Context()
	project, err := intake.Store.ProjectForRepo(ctx, "owner/repo")
	if err != nil {
		t.Fatal(err)
	}
	intake.Repositories = []string{"owner/bare"}
	_, _, err = intake.Run(ctx, RunRequest{Key: "k", Project: project.ID, Prompt: "Do it"}, "alice")
	if !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), `repository "owner/repo" of project "owner-repo" is not connected`) {
		t.Fatalf("err = %v", err)
	}
}
