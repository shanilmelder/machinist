package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeContainers runs a step in its own image as a plain command and records
// when services start and stop.
type fakeContainers struct {
	events   *[]string
	startErr error
}

func (f fakeContainers) StepCommand(step Step) ([]string, error) {
	*f.events = append(*f.events, "image "+step.Name+" "+step.Image)
	return []string{"sh", "-c", "echo in-image > ran-in-image; " + step.Run}, nil
}

func (f fakeContainers) StartServices(_ context.Context, step Step) (func(), error) {
	if f.startErr != nil {
		return nil, f.startErr
	}
	*f.events = append(*f.events, "start "+step.Name)
	return func() { *f.events = append(*f.events, "stop "+step.Name) }, nil
}

func TestAStepInItsOwnImageRunsThroughContainers(t *testing.T) {
	var events []string
	request := stepsRequest(
		Step{Name: "same", Run: "touch same", Image: "job:1"},
		Step{Name: "build", Run: "touch built", Image: "rust:1"},
		Step{Name: "e2e", Run: `test -f built && touch e2e && echo ran >> "$MACHINIST_DIR/e2e"`, Services: []Service{{Name: "db", Image: "postgres:17"}}},
	)
	workspace := prepare(t, request)
	workspace.Image, workspace.Containers = "job:1", fakeContainers{events: &events}
	result := RunSteps(t.Context(), request, workspace, t.TempDir())
	if result.State != StateSucceeded {
		t.Fatalf("result = %+v", result)
	}
	// A step in the job's own image runs here; the others go to Containers,
	// and services start before their step and stop after it.
	if want := []string{"image build rust:1", "start e2e", "stop e2e"}; !slices.Equal(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
	for _, file := range []string{"same", "built", "ran-in-image", "e2e"} {
		if _, err := os.Stat(filepath.Join(workspace.Directory, file)); err != nil {
			t.Errorf("%s: %v", file, err)
		}
	}
}

func TestAStepNeedingContainersFailsWhereThereAreNone(t *testing.T) {
	for _, step := range []Step{
		{Name: "build", Run: "true", Image: "rust:1"},
		{Name: "e2e", Run: "true", Services: []Service{{Name: "db", Image: "postgres:17"}}},
	} {
		result, _ := run(t, stepsRequest(step))
		if result.State != StateFailed || !strings.Contains(result.Error, "use a Docker runner") {
			t.Fatalf("%s: result = %+v", step.Name, result)
		}
	}
}

func TestAStepWhoseServicesFailToStartFailsWithoutRunning(t *testing.T) {
	var events []string
	request := stepsRequest(Step{Name: "e2e", Run: "touch ran", Services: []Service{{Name: "db", Image: "postgres:17"}}})
	workspace := prepare(t, request)
	workspace.Containers = fakeContainers{events: &events, startErr: errors.New("service db did not take connections")}
	result := RunSteps(t.Context(), request, workspace, t.TempDir())
	if result.State != StateFailed || !strings.Contains(result.Error, "start services: service db did not take connections") {
		t.Fatalf("result = %+v", result)
	}
	if _, err := os.Stat(filepath.Join(workspace.Directory, "ran")); !os.IsNotExist(err) {
		t.Fatal("the step ran without its services")
	}
}

func TestImagesListsEveryStepsAndServicesImageOnce(t *testing.T) {
	steps := []Step{
		{Name: "a", Image: "rust:1"},
		{Name: "g", Parallel: []Step{{Name: "b", Image: "node:22", Services: []Service{{Name: "db", Image: "postgres:17"}}}, {Name: "c", Image: "rust:1"}}},
		{Name: "l", Loop: &Loop{Max: 2, Until: "true", Steps: []Step{{Name: "d", Services: []Service{{Name: "cache", Image: "redis:8"}}}}}},
	}
	if got := Images(steps); !slices.Equal(got, []string{"rust:1", "node:22", "postgres:17", "redis:8"}) {
		t.Fatalf("Images() = %v", got)
	}
}
