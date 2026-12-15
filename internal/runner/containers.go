package runner

import (
	"context"
	"fmt"
)

// Containers starts the containers a step needs beyond the job's own: one in
// the step's image, and the step's services. A run on a Docker runner has
// them; a run anywhere else does not, and fails a step that needs them.
type Containers interface {
	// StepCommand is the command that runs step in its own image, from
	// inside the job, in place of sh -c and the step's run. It takes the
	// step's environment, input and output as a process would.
	StepCommand(step Step) ([]string, error)
	// StartServices starts step's services and waits until each that names a
	// port accepts connections. stop removes them, and is safe to call once
	// whatever StartServices returned.
	StartServices(ctx context.Context, step Step) (stop func(), err error)
}

// OwnImage reports whether step runs in an image other than the job's.
func (w Workspace) OwnImage(step Step) bool {
	return step.Image != "" && step.Image != w.Image
}

// stepArgs is the command a step runs: sh -c and its run, or, for a step in
// an image of its own, the command Containers gives.
func stepArgs(step Step, workspace Workspace) ([]string, error) {
	if !workspace.OwnImage(step) {
		return []string{"sh", "-e", "-c", step.Run}, nil
	}
	if workspace.Containers == nil {
		return nil, fmt.Errorf("the step runs in %s, and this runner cannot run a step in an image of its own; use a Docker runner", step.Image)
	}
	return workspace.Containers.StepCommand(step)
}

// startServices starts step's services, or does nothing for a step with none.
func startServices(ctx context.Context, step Step, workspace Workspace) (func(), error) {
	if len(step.Services) == 0 {
		return func() {}, nil
	}
	if workspace.Containers == nil {
		return nil, fmt.Errorf("the step has services, and this runner cannot start them; use a Docker runner")
	}
	stop, err := workspace.Containers.StartServices(ctx, step)
	if err != nil {
		return nil, fmt.Errorf("start services: %w", err)
	}
	return stop, nil
}
