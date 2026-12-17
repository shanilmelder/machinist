package runner

import (
	"path/filepath"
	"testing"
)

func TestAStepSeesItsJobsTeamLabel(t *testing.T) {
	for label, want := range map[string]string{"team:video": "team:video", "": "unset"} {
		root := t.TempDir()
		req := RunRequest{
			RunID:         "run_111122223333444455557777",
			TicketID:      "t_team",
			Preset:        "plan",
			Branch:        "machinist/t_team",
			Prompt:        "Plan",
			TimeoutMillis: 30_000,
			GitName:       "bot",
			GitEmail:      "bot@example.com",
			TeamLabel:     label,
			Steps: []Step{
				{Name: "check-env", Run: `printf "%s" "${MACHINIST_TEAM_LABEL-unset}" > "$MACHINIST_DIR/result.md"`},
			},
		}
		ws, err := PrepareWorkspace(WorkspaceOptions{Request: req, Root: root, Home: filepath.Join(root, "home")})
		if err != nil {
			t.Fatalf("PrepareWorkspace: %v", err)
		}
		res := RunSteps(t.Context(), req, ws, t.TempDir())
		if res.State != StateSucceeded || res.Report == nil || res.Report.Summary != want {
			t.Fatalf("team label %q: state %s, report %+v, want %q", label, res.State, res.Report, want)
		}
	}
}
