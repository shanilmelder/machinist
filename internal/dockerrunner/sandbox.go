// Package dockerrunner runs the steps of one job per ephemeral Docker container.
package dockerrunner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
)

const (
	// ExchangeDirectory holds request.json, result.json and runtime/runs/<id>/events.jsonl.
	ExchangeDirectory = "/exchange"
	// WorkDirectory holds the isolated per-run workspace and control mounts.
	WorkDirectory = "/work"
	// HomeDirectory is the isolated per-run home directory inside the container.
	HomeDirectory = "/home/agent"

	// maxRequestBytes bounds request.json inside the sandbox: 4 MiB of factory
	// files plus a 4 MiB raw checkpoint (~5.33 MiB base64 in JSON) and headroom,
	// safely below agentrunner.Client's 32 MiB response cap.
	maxRequestBytes = 16 << 20
)

// Sandbox executes one run inside an ephemeral Docker container. It reads
// request.json from exchange, runs all steps in root with isolated home, writes
// result.json atomically, and returns so the container exits cleanly.
func Sandbox(ctx context.Context, exchange, root, home string) error {
	request, err := readRequest(exchange)
	if err != nil {
		return err
	}
	result := runRequest(ctx, request, exchange, root, home)
	body, err := json.Marshal(result)
	if err != nil {
		return fmt.Errorf("encode sandbox result: %w", err)
	}
	return writeResultAtomic(filepath.Join(exchange, "result.json"), body)
}

func readRequest(exchange string) (runner.RunRequest, error) {
	file, err := os.Open(filepath.Join(exchange, "request.json"))
	if err != nil {
		return runner.RunRequest{}, fmt.Errorf("read sandbox request: %w", err)
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, maxRequestBytes+1))
	if err != nil {
		return runner.RunRequest{}, fmt.Errorf("read sandbox request: %w", err)
	}
	if len(body) > maxRequestBytes {
		return runner.RunRequest{}, errors.New("sandbox request exceeds size limit")
	}
	var request runner.RunRequest
	if err := json.Unmarshal(body, &request); err != nil {
		return runner.RunRequest{}, fmt.Errorf("decode sandbox request: %w", err)
	}
	return request, nil
}

// sandboxToken is the run's token inside the container. The connector strips
// it from request.json, so it never touches disk, and passes the token it
// chose in GH_TOKEN instead: the run's own, which for an Azure DevOps run is
// its only one, or for GitHub the runner's GH_TOKEN. So GH_TOKEN here is the
// run's token, not a fallback that GitHub alone may use.
func sandboxToken(request runner.RunRequest, environmentToken string) (string, error) {
	if request.GitHubToken == "" {
		request.GitHubToken = environmentToken
	}
	return runner.RunToken(request, "")
}

func runRequest(ctx context.Context, request runner.RunRequest, exchange, root, home string) runner.RunResult {
	failure := func(err error) runner.RunResult {
		state := runner.StateFailed
		if ctx.Err() != nil {
			state = runner.StateCancelled
		}
		return runner.RunResult{State: state, Error: err.Error()}
	}
	token, err := sandboxToken(request, os.Getenv("GH_TOKEN"))
	if err != nil {
		return failure(err)
	}
	// The connector passes the run's MCP access tokens in the environment,
	// not in request.json, so they never touch disk.
	if body := os.Getenv(protocol.MCPTokensEnv); body != "" {
		if err := json.Unmarshal([]byte(body), &request.MCPTokens); err != nil {
			return failure(fmt.Errorf("read the run's MCP tokens: %w", err))
		}
	}
	containers := sandboxContainers{exchange: exchange, executable: executable(), tokens: TokenDirectory}
	refreshTokens(&request, token, os.Getenv(RefreshVariable), containers)
	workspace, err := runner.PrepareWorkspace(runner.WorkspaceOptions{
		Request:     request,
		Root:        root,
		GitHubToken: token,
		Environment: stepEnvironment(os.Environ()),
		Home:        home,
		Image:       os.Getenv(JobImageVariable),
		Containers:  containers,
	})
	if err != nil {
		return failure(err)
	}
	// The runner outside makes the pause file when someone pauses the job.
	request.PauseRequested = runner.PauseFlag(exchange)
	return runner.RunSteps(ctx, request, workspace, filepath.Join(exchange, "runtime"))
}

// refreshTokens lets each step start with fresh tokens, as on a local runner,
// for the kinds the runner answers asks for: refresh is RefreshVariable, the
// kinds comma separated. So the run may outlast the hour a GitHub App token
// lasts. token is the run's token, which the connector kept out of
// request.json.
func refreshTokens(request *runner.RunRequest, token, refresh string, containers sandboxContainers) {
	kinds := strings.Split(refresh, ",")
	if slices.Contains(kinds, kindGitHubToken) && token != "" {
		request.GitHubToken = token
		request.RefreshToken = containers.GitHubToken
	}
	if slices.Contains(kinds, kindMCPTokens) && len(request.MCPTokens) > 0 {
		request.RefreshMCPTokens = containers.MCPTokens
	}
}

// stepEnvironment keeps the container's environment except variables that
// PrepareWorkspace sets itself.
func stepEnvironment(environ []string) []string {
	skip := []string{"HOME", "GH_TOKEN", "GITHUB_TOKEN", protocol.MCPTokensEnv, JobImageVariable, RefreshVariable}
	kept := []string{}
next:
	for _, entry := range runner.SanitizedEnvironment(environ) {
		name, _, _ := strings.Cut(entry, "=")
		for _, unwanted := range skip {
			if name == unwanted {
				continue next
			}
		}
		kept = append(kept, entry)
	}
	return kept
}

func writeResultAtomic(path string, body []byte) error {
	temporary := path + ".tmp"
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create sandbox result: %w", err)
	}
	_, writeErr := file.Write(body)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		_ = os.Remove(temporary)
		return fmt.Errorf("write sandbox result: %w", err)
	}
	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return fmt.Errorf("publish sandbox result: %w", err)
	}
	return nil
}

// executable is the machinist running the sandbox, which a step in its own
// image runs to ask for its container.
func executable() string {
	if path, err := os.Executable(); err == nil {
		return path
	}
	return "machinist"
}
