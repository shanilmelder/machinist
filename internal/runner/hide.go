package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// hideTimeout bounds each git command that hides or restores paths.
const hideTimeout = time.Minute

// hidePaths takes paths out of the workspace's working tree with a sparse
// checkout, so the step that runs next cannot read them there. A sparse
// checkout removes the files without staging their deletion, so the step's
// own git add -A cannot delete them either. It returns the function that puts
// them back. With no paths it does nothing.
//
// It refuses a workspace that is not a git checkout, one that already uses a
// sparse checkout, and paths with changes that are not committed, which a
// sparse checkout would leave in place or lose.
func hidePaths(ctx context.Context, workspace Workspace, paths []string) (restore func() error, err error) {
	if len(paths) == 0 {
		return func() error { return nil }, nil
	}
	git := func(ctx context.Context, args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, hideTimeout)
		defer cancel()
		command := exec.CommandContext(ctx, "git", args...)
		command.Dir = workspace.Directory
		command.Env = workspace.Environment
		var stdout, stderr bytes.Buffer
		command.Stdout, command.Stderr = &stdout, &stderr
		if err := command.Run(); err != nil {
			if said := strings.TrimSpace(stderr.String()); said != "" {
				return "", fmt.Errorf("git %s: %s", args[0], said)
			}
			return "", fmt.Errorf("git %s: %w", args[0], err)
		}
		return strings.TrimSpace(stdout.String()), nil
	}
	if inside, err := git(ctx, "rev-parse", "--is-inside-work-tree"); err != nil || inside != "true" {
		return nil, errors.New("hide needs the workspace to be a git checkout; put the step after checkout")
	}
	if sparse, _ := git(ctx, "config", "--get", "core.sparseCheckout"); sparse == "true" {
		return nil, errors.New("hide cannot be used when the workspace already uses a sparse checkout")
	}
	status, err := git(ctx, append([]string{"status", "--porcelain", "--untracked-files=all", "--"}, paths...)...)
	if err != nil {
		return nil, err
	}
	if status != "" {
		return nil, fmt.Errorf("hide: commit the changes to %s first, or they would be left in view or lost:\n%s", strings.Join(paths, ", "), status)
	}
	patterns := []string{"sparse-checkout", "set", "--no-cone", "/*"}
	for _, path := range paths {
		patterns = append(patterns, "!/"+path)
	}
	if _, err := git(ctx, patterns...); err != nil {
		// Put back anything a half-done set took away.
		_, _ = git(context.WithoutCancel(ctx), "sparse-checkout", "disable")
		return nil, err
	}
	return func() error {
		// Put the paths back even when the step was cancelled.
		_, err := git(context.WithoutCancel(ctx), "sparse-checkout", "disable")
		if err != nil {
			return fmt.Errorf("put back the hidden paths: %w", err)
		}
		return nil
	}, nil
}
