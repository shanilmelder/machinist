package agentrunner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/forge"
	"github.com/owainlewis/machinist/internal/runner"
)

// checkStep proves a step can reach the repository with the run's token.
const checkStep = `if [ "$MACHINIST_FORGE" = azure-devops ]; then
  git ls-remote "$MACHINIST_REPO_URL" HEAD > /dev/null
else
  git ls-remote "https://github.com/$MACHINIST_REPO.git" HEAD > /dev/null
fi`

// azureCheckTokens are where a check of an Azure DevOps repository finds a
// token, in order: runs get theirs from the control plane, so a check needs
// one of its own.
var azureCheckTokens = []string{"AZURE_DEVOPS_TOKEN", "AZURE_DEVOPS_PAT"}

// checkEnv reads the environment the check runs in.
var checkEnv = os.Getenv

// Check runs one real step on this runner and prints whether it worked.
func Check(ctx context.Context, executor Executor, runnerConfig config.Runner, repository string, output io.Writer) error {
	repo, err := forge.ParseRepo(repository)
	if err != nil {
		return fmt.Errorf("--repo: %w", err)
	}
	repository = repo.String()
	token := ""
	if repo.Provider == forge.AzureDevOps {
		for _, name := range azureCheckTokens {
			if token = strings.TrimSpace(checkEnv(name)); token != "" {
				break
			}
		}
		if token == "" {
			return fmt.Errorf("set AZURE_DEVOPS_PAT to a personal access token that can read %s: runs get their token from the control plane, but a check needs its own", repository)
		}
	}
	random := make([]byte, 12)
	if _, err := rand.Read(random); err != nil {
		return err
	}
	runID := "run_" + hex.EncodeToString(random)
	result := executor.Execute(ctx, runner.RunRequest{
		RunID:         runID,
		TicketID:      "check",
		Preset:        "check",
		Repository:    repository,
		Branch:        "machinist/check-" + hex.EncodeToString(random[:4]),
		Vars:          map[string]string{"repo": repository},
		Prompt:        "This is a setup check.",
		Steps:         []runner.Step{{Name: "reach-repository", Run: checkStep}},
		TimeoutMillis: time.Minute.Milliseconds(),
		GitName:       "machinist-check",
		GitEmail:      "machinist-check@users.noreply.github.com",
		GitHubToken:   token,
	})
	_ = os.RemoveAll(filepath.Join(runnerConfig.DataDirectory, "runs", runID))
	if result.State != runner.StateSucceeded {
		fmt.Fprintf(output, "failed: %s\n", result.Error)
		return errors.New("runner check failed")
	}
	fmt.Fprintf(output, "ok: a step reached %s, with %d variables from env\n", repository, len(runnerConfig.EffectiveEnv()))
	return nil
}
