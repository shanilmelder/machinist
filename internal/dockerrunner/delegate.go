package dockerrunner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
)

// A step that runs in an image of its own, or that has services, asks the
// runner for the containers through the exchange directory, the one
// directory the job's container shares with the runner. Each ask is a
// directory, containers/<id>, holding:
//
//	request.json  what is asked: a step to run, or a step's services
//	stdin         a step's input, written before request.json
//	alive         touched every second while the asker waits
//	stop          made when the asker no longer needs the containers
//	stdout        a step's output, which the runner writes
//	stderr
//	done.json     how the step ended, or whether the services started
//	stopped       made by the runner once the services are gone
//
// The runner trusts nothing in the request but the step's name and its
// environment: it runs the command and image the run request gives that step,
// and adds the run's secrets itself, so they never touch disk.
//
// The job's container asks the same way for a fresh token before each step,
// since it cannot reach the control plane itself. The runner gets one and
// puts it, with docker exec, in the container's TokenDirectory, which is in
// memory, so the token never touches disk either; done.json only says
// whether it is there.
const (
	containersDirectory = "containers"
	requestFile         = "request.json"
	stdinFile           = "stdin"
	stdoutFile          = "stdout"
	stderrFile          = "stderr"
	aliveFile           = "alive"
	stopFile            = "stop"
	doneFile            = "done.json"
	stoppedFile         = "stopped"

	// HostEnvVariable names, in the job's container, the variables the
	// runner gives it itself, comma separated, so a step's environment can
	// be written down without them.
	HostEnvVariable = "MACHINIST_HOST_ENV"
	// JobImageVariable is the image the job's container runs.
	JobImageVariable = "MACHINIST_JOB_IMAGE"
	// RefreshVariable is set in the job's container when the runner answers
	// asks for fresh tokens.
	RefreshVariable = "MACHINIST_REFRESH_TOKENS"
	// TokenDirectory is the in-memory directory of the job's container that
	// fresh tokens are put in.
	TokenDirectory = "/run/machinist"

	githubTokenFile = "github-token"
	mcpTokensFile   = "mcp-tokens"
	maxTokenBytes   = 1 << 20
	// tokenWait bounds how long a step waits for a fresh token before it
	// starts with the one it has.
	tokenWait = time.Minute

	heartbeatInterval = time.Second
	// staleAfter is how long the runner waits for a heartbeat before it
	// takes the asker for gone and removes its containers.
	staleAfter    = 15 * time.Second
	pollInterval  = 100 * time.Millisecond
	stopWait      = 30 * time.Second
	maxStdinBytes = 16 << 20
	maxEnvBytes   = 1 << 20
)

// Request kinds.
const (
	kindStep        = "step"
	kindServices    = "services"
	kindGitHubToken = "github-token"
	kindMCPTokens   = "mcp-tokens"
)

// containerRequest is what an ask's request.json holds.
type containerRequest struct {
	Kind string `json:"kind"`
	Step string `json:"step"`
	// Env is a step's environment without the runner's own variables.
	Env []string `json:"env,omitempty"`
}

// containerDone is what done.json holds.
type containerDone struct {
	ExitCode int    `json:"exit_code"`
	Error    string `json:"error,omitempty"`
}

// sandboxContainers asks the runner for a run's containers, and for fresh
// tokens, from inside the job's container.
type sandboxContainers struct {
	exchange   string
	executable string
	// tokens is where the runner puts fresh tokens: TokenDirectory.
	tokens string
}

var _ runner.Containers = sandboxContainers{}

// newAskID names one ask.
func newAskID() (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

// validAskID keeps an ask's directory to one plain name.
func validAskID(id string) bool {
	if len(id) != 24 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

// StepCommand runs machinist sandbox step, which asks the runner to run step
// in its image and stands in for it: same input, output and exit status.
func (s sandboxContainers) StepCommand(step runner.Step) ([]string, error) {
	return []string{s.executable, "sandbox", "step", step.Name}, nil
}

// StartServices asks the runner for step's services, then waits for each
// that names a port to take connections.
func (s sandboxContainers) StartServices(ctx context.Context, step runner.Step) (func(), error) {
	ask, err := s.newAsk()
	if err != nil {
		return nil, err
	}
	heartbeat := ask.beat()
	stop := func() {
		heartbeat()
		ask.stop()
		ask.waitFor(stoppedFile, stopWait)
	}
	if err := ask.send(containerRequest{Kind: kindServices, Step: step.Name}); err != nil {
		stop()
		return nil, err
	}
	done, err := ask.wait(ctx)
	if err == nil && done.Error != "" {
		err = errors.New(done.Error)
	}
	if err != nil {
		stop()
		return nil, err
	}
	for _, service := range step.Services {
		if service.Port == 0 {
			continue
		}
		timeout := runner.DefaultServiceReadyTimeout
		if service.ReadyTimeoutMillis > 0 {
			timeout = time.Duration(service.ReadyTimeoutMillis) * time.Millisecond
		}
		if err := waitForPort(ctx, service.Name, service.Port, timeout); err != nil {
			stop()
			return nil, err
		}
	}
	return stop, nil
}

// GitHubToken asks the runner for a fresh token for the run's repository.
func (s sandboxContainers) GitHubToken(ctx context.Context) (string, error) {
	body, err := s.freshTokens(ctx, kindGitHubToken, githubTokenFile)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(body)), nil
}

// MCPTokens asks the runner for fresh MCP access tokens, by server.
func (s sandboxContainers) MCPTokens(ctx context.Context) (map[string]string, error) {
	body, err := s.freshTokens(ctx, kindMCPTokens, mcpTokensFile)
	if err != nil {
		return nil, err
	}
	var tokens map[string]string
	if err := json.Unmarshal(body, &tokens); err != nil {
		return nil, fmt.Errorf("read the fresh MCP tokens: %w", err)
	}
	return tokens, nil
}

// freshTokens asks for kind and reads, then removes, the file the runner put
// the tokens in.
func (s sandboxContainers) freshTokens(ctx context.Context, kind, name string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, tokenWait)
	defer cancel()
	path := filepath.Join(s.tokens, name)
	_ = os.Remove(path)
	ask, err := s.newAsk()
	if err != nil {
		return nil, err
	}
	heartbeat := ask.beat()
	defer heartbeat()
	if err := ask.send(containerRequest{Kind: kind}); err != nil {
		return nil, err
	}
	done, err := ask.wait(ctx)
	if err != nil {
		ask.stop()
		return nil, err
	}
	if done.Error != "" {
		return nil, errors.New(done.Error)
	}
	body, err := os.ReadFile(path)
	_ = os.Remove(path)
	return body, err
}

// ReceiveTokens is machinist sandbox tokens, which the runner runs in the
// job's container with docker exec. It writes each token getenv holds to
// directory, all at once, so the sandbox never reads part of one.
func ReceiveTokens(directory string, getenv func(string) string) error {
	for name, file := range map[string]string{"GH_TOKEN": githubTokenFile, protocol.MCPTokensEnv: mcpTokensFile} {
		value := getenv(name)
		if value == "" {
			continue
		}
		if len(value) > maxTokenBytes {
			return fmt.Errorf("the fresh %s is too big", name)
		}
		temporary, err := os.CreateTemp(directory, ".token-*")
		if err != nil {
			return err
		}
		_, writeErr := temporary.WriteString(value)
		if err := errors.Join(writeErr, temporary.Close()); err != nil {
			_ = os.Remove(temporary.Name())
			return err
		}
		if err := os.Rename(temporary.Name(), filepath.Join(directory, file)); err != nil {
			_ = os.Remove(temporary.Name())
			return err
		}
	}
	return nil
}

// waitForPort waits until host takes TCP connections on port.
func waitForPort(ctx context.Context, host string, port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	address := net.JoinHostPort(host, strconv.Itoa(port))
	var dialer net.Dialer
	for {
		attempt, cancel := context.WithTimeout(ctx, 2*time.Second)
		conn, err := dialer.DialContext(attempt, "tcp", address)
		cancel()
		if err == nil {
			conn.Close()
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("service %s did not take connections on port %d within %s", host, port, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// ask is one ask's directory, seen from the job's container.
type ask struct {
	directory string
}

func (s sandboxContainers) newAsk() (ask, error) {
	id, err := newAskID()
	if err != nil {
		return ask{}, err
	}
	directory := filepath.Join(s.exchange, containersDirectory, id)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return ask{}, fmt.Errorf("ask for containers: %w", err)
	}
	return ask{directory: directory}, nil
}

// send writes the request last, so the runner never reads half of one.
func (a ask) send(request containerRequest) error {
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	temporary := filepath.Join(a.directory, requestFile+".tmp")
	if err := os.WriteFile(temporary, body, 0o600); err != nil {
		return fmt.Errorf("ask for containers: %w", err)
	}
	return os.Rename(temporary, filepath.Join(a.directory, requestFile))
}

// beat touches alive every second until the returned function is called.
func (a ask) beat() func() {
	path := filepath.Join(a.directory, aliveFile)
	touch := func() { _ = os.WriteFile(path, []byte(strconv.FormatInt(time.Now().Unix(), 10)), 0o600) }
	touch()
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		ticker := time.NewTicker(heartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				touch()
			}
		}
	}()
	var once bool
	return func() {
		if !once {
			once = true
			close(done)
			<-finished
		}
	}
}

func (a ask) stop() {
	_ = os.WriteFile(filepath.Join(a.directory, stopFile), nil, 0o600)
}

// waitFor waits up to timeout for the runner to make name.
func (a ask) waitFor(name string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(a.directory, name)); err == nil {
			return true
		}
		time.Sleep(pollInterval)
	}
	return false
}

// wait waits for done.json.
func (a ask) wait(ctx context.Context) (containerDone, error) {
	for {
		if done, ok := a.done(); ok {
			return done, nil
		}
		select {
		case <-ctx.Done():
			return containerDone{}, ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

func (a ask) done() (containerDone, bool) {
	body, err := os.ReadFile(filepath.Join(a.directory, doneFile))
	if err != nil {
		return containerDone{}, false
	}
	var done containerDone
	if err := json.Unmarshal(body, &done); err != nil {
		return containerDone{ExitCode: 1, Error: "the runner's answer could not be read"}, true
	}
	return done, true
}

// RunStep is machinist sandbox step: it asks the runner to run step in its
// own image with this process's input and environment, copies the step's
// output to its own, and returns the step's exit status. Cancelling ctx stops
// the step.
func RunStep(ctx context.Context, exchange, step string, stdin io.Reader, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "machinist: %v\n", err)
		return 1
	}
	ask, err := (sandboxContainers{exchange: exchange}).newAsk()
	if err != nil {
		return fail(err)
	}
	input, err := io.ReadAll(io.LimitReader(stdin, maxStdinBytes+1))
	if err != nil {
		return fail(fmt.Errorf("read the step's input: %w", err))
	}
	if len(input) > maxStdinBytes {
		return fail(errors.New("the step's input is too big to hand to another container"))
	}
	if err := os.WriteFile(filepath.Join(ask.directory, stdinFile), input, 0o600); err != nil {
		return fail(err)
	}
	heartbeat := ask.beat()
	defer heartbeat()
	if err := ask.send(containerRequest{Kind: kindStep, Step: step, Env: stepEnvironmentToSend(os.Environ())}); err != nil {
		return fail(err)
	}
	streams := []*follower{
		{path: filepath.Join(ask.directory, stdoutFile), to: stdout},
		{path: filepath.Join(ask.directory, stderrFile), to: stderr},
	}
	copyOutput := func() {
		for _, stream := range streams {
			stream.copy()
		}
	}
	defer func() {
		for _, stream := range streams {
			stream.close()
		}
	}()
	var stopBy time.Time
	for {
		copyOutput()
		if done, ok := ask.done(); ok {
			copyOutput()
			if done.Error != "" {
				fmt.Fprintf(stderr, "machinist: %s\n", done.Error)
			}
			return done.ExitCode
		}
		switch {
		case ctx.Err() != nil && stopBy.IsZero():
			// The step was cancelled or timed out: the runner removes
			// its container, and done.json says how it ended.
			ask.stop()
			stopBy = time.Now().Add(stopWait)
		case !stopBy.IsZero() && time.Now().After(stopBy):
			fmt.Fprintln(stderr, "machinist: the runner did not stop the step's container")
			return 1
		}
		time.Sleep(pollInterval)
	}
}

// follower copies what the runner appends to a file.
type follower struct {
	path string
	to   io.Writer
	file *os.File
}

func (f *follower) copy() {
	if f.file == nil {
		file, err := os.Open(f.path)
		if err != nil {
			return
		}
		f.file = file
	}
	_, _ = io.Copy(f.to, f.file)
}

func (f *follower) close() {
	if f.file != nil {
		f.file.Close()
	}
}

// stepEnvironmentToSend is a step's environment without what the runner
// gives a container itself: the repository host's token and what derives
// from it, MCP access tokens, the variables runner.yaml passes, proxy
// settings, and PATH, which comes from the step's image.
func stepEnvironmentToSend(environ []string) []string {
	withheld := []string{"PATH", "GH_TOKEN", "GITHUB_TOKEN", protocol.MCPTokensEnv, HostEnvVariable}
	for _, entry := range environ {
		if value, ok := strings.CutPrefix(entry, HostEnvVariable+"="); ok {
			withheld = append(withheld, strings.Split(value, ",")...)
		}
		if value, ok := strings.CutPrefix(entry, "MACHINIST_REPO="); ok {
			withheld = append(withheld, runner.HostEnvironmentNames(value)...)
		}
	}
	kept := []string{}
	size := 0
	for _, entry := range environ {
		name, _, _ := strings.Cut(entry, "=")
		if slices.Contains(withheld, name) || size+len(entry) > maxEnvBytes {
			continue
		}
		size += len(entry)
		kept = append(kept, entry)
	}
	return kept
}
