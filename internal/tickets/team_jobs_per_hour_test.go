package tickets

import (
	"errors"
	"testing"
)

func TestATeamKeepsItsOwnJobsPerHour(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	video, err := store.CreateTeam(ctx, NewTeam{Name: "Video", Label: "team:video"})
	if err != nil {
		t.Fatal(err)
	}
	if video.JobsPerHour != 0 {
		t.Fatalf("a new team's jobs per hour = %d, want 0 (the tracker's)", video.JobsPerHour)
	}

	perHour := 25
	video, err = store.UpdateTeam(ctx, video.ID, TeamChange{JobsPerHour: &perHour})
	if err != nil {
		t.Fatal(err)
	}
	if video.JobsPerHour != 25 || video.Name != "Video" || video.Label != "team:video" {
		t.Fatalf("team = %+v, want 25 jobs per hour and the same name and label", video)
	}
	// Renaming keeps it.
	name := "Video team"
	if video, err = store.UpdateTeam(ctx, video.ID, TeamChange{Name: &name}); err != nil || video.JobsPerHour != 25 {
		t.Fatalf("renamed team = %+v, %v; want 25 jobs per hour kept", video, err)
	}
	if listed, err := store.Teams(ctx); err != nil || len(listed) != 1 || listed[0].JobsPerHour != 25 {
		t.Fatalf("Teams = %+v, %v", listed, err)
	}

	for _, bad := range []int{-1, MaxTeamJobsPerHour + 1} {
		var invalid InvalidTeamError
		if _, err := store.UpdateTeam(ctx, video.ID, TeamChange{JobsPerHour: &bad}); !errors.As(err, &invalid) {
			t.Errorf("jobs per hour %d: err = %v, want InvalidTeamError", bad, err)
		}
	}

	zero := 0
	if video, err = store.UpdateTeam(ctx, video.ID, TeamChange{JobsPerHour: &zero}); err != nil || video.JobsPerHour != 0 {
		t.Fatalf("back to the tracker's: %+v, %v", video, err)
	}
}
