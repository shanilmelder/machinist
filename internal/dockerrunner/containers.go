package dockerrunner

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
)

// Roles of the containers a job's steps ask for.
const (
	roleStep    = "step"
	roleService = "service"
)

const (
	// maxAsks bounds how many asks a run makes, and maxActiveAsks how many
	// the runner serves at once: a group runs at most eight branches.
	maxAsks       = 1000
	maxActiveAsks = 16
	// stepScript puts the run's scripts first on the image's own PATH, then
	// runs the step as the job's container would.
	stepScript = `PATH="$MACHINIST_DIR/scripts:$PATH"; export PATH; exec sh -e -c "$MACHINIST_STEP_RUN"`
)

var environmentName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// containerHost serves a run's asks: for containers, a step in its own image
// and a step's services, and for fresh tokens. It runs on the runner, beside
// the job's container.
type containerHost struct {
	connector  Connector
	cfg        config.Docker
	request    runner.RunRequest
	runID      string
	job        string
	dirs       RunDirs
	user       string
	exchange   *os.Root
	runnerArgs []string

	mu sync.Mutex
	// secrets are the variables the runner gives a step's container itself,
	// by name; secretArgs passes them as bare -e NAME. A fresh token
	// replaces the ones that hold it.
	secrets    map[string]string
	secretArgs []string
	// mcpTokens are the run's MCP access tokens, by server.
	mcpTokens map[string]string
	network   string
	asks      sync.WaitGroup
	seen      map[string]bool
	active    int
}

// newContainerHost prepares to serve the run's asks. token and mcpTokens are
// what the job's container got.
func (c Connector) newContainerHost(request runner.RunRequest, dirs RunDirs, user, job, token, mcpTokens string, exchange *os.Root) (*containerHost, error) {
	cfg := c.Config.WithDefaults()
	runnerArgs, secrets, _ := c.runnerEnvironment(cfg)
	if request.Repository != "" {
		entries, err := runner.HostEnvironment(token, request.Repository)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			name, value, _ := strings.Cut(entry, "=")
			secrets[name] = value
		}
	}
	var servers map[string]string
	if mcpTokens != "" {
		secrets[protocol.MCPTokensEnv] = mcpTokens
		if err := json.Unmarshal([]byte(mcpTokens), &servers); err != nil {
			return nil, fmt.Errorf("read the run's MCP tokens: %w", err)
		}
	}
	host := &containerHost{
		connector:  c,
		cfg:        cfg,
		request:    request,
		runID:      request.RunID,
		job:        job,
		dirs:       dirs,
		user:       user,
		exchange:   exchange,
		secrets:    secrets,
		mcpTokens:  servers,
		runnerArgs: runnerArgs,
		seen:       map[string]bool{},
	}
	for _, name := range slices.Sorted(maps.Keys(secrets)) {
		if !slices.Contains(runnerArgs, name) {
			host.secretArgs = append(host.secretArgs, "-e", name)
		}
	}
	return host, nil
}

// refreshes are the kinds of token the runner can get the run fresh ones of,
// comma separated, as RefreshVariable holds them.
func refreshes(request runner.RunRequest) string {
	var kinds []string
	if request.GitHubToken != "" && request.RefreshToken != nil {
		kinds = append(kinds, kindGitHubToken)
	}
	if len(request.MCPTokens) > 0 && request.RefreshMCPTokens != nil {
		kinds = append(kinds, kindMCPTokens)
	}
	return strings.Join(kinds, ",")
}

// needed reports whether the run has a step that asks for containers.
func needed(request runner.RunRequest) bool {
	for _, step := range runner.Flatten(request.Steps) {
		if step.Image != "" || len(step.Services) > 0 {
			return true
		}
	}
	return false
}

// serve answers asks until ctx ends, then waits for the asks it took to
// finish removing their containers.
func (h *containerHost) serve(ctx context.Context) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		h.take(ctx)
		select {
		case <-ctx.Done():
			h.asks.Wait()
			return
		case <-ticker.C:
		}
	}
}

// take starts serving every new ask whose request is complete.
func (h *containerHost) take(ctx context.Context) {
	directory, err := h.exchange.Open(containersDirectory)
	if err != nil {
		return
	}
	entries, err := directory.ReadDir(maxAsks + 1)
	directory.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return
	}
	for _, entry := range entries {
		id := entry.Name()
		if !entry.IsDir() || !validAskID(id) {
			continue
		}
		h.mu.Lock()
		if h.seen[id] {
			h.mu.Unlock()
			continue
		}
		request, ok := h.readRequest(id)
		if !ok {
			h.mu.Unlock()
			continue
		}
		h.seen[id] = true
		refused := ""
		switch {
		case len(h.seen) > maxAsks:
			refused = fmt.Sprintf("the run asked the runner more than %d times", maxAsks)
		case h.active >= maxActiveAsks:
			refused = fmt.Sprintf("the run has %d asks of the runner open already", maxActiveAsks)
		default:
			h.active++
		}
		h.mu.Unlock()
		if refused != "" {
			h.finish(id, containerDone{ExitCode: 1, Error: refused})
			continue
		}
		h.asks.Add(1)
		go func() {
			defer h.asks.Done()
			defer func() {
				h.mu.Lock()
				h.active--
				h.mu.Unlock()
			}()
			h.answer(ctx, id, request)
		}()
	}
}

// readRequest reads an ask's request.json once the sandbox has written it.
func (h *containerHost) readRequest(id string) (containerRequest, bool) {
	file, _, err := openRegularFileInRoot(h.exchange, path.Join(containersDirectory, id, requestFile))
	if err != nil {
		return containerRequest{}, false
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, maxEnvBytes+64<<10))
	if err != nil {
		return containerRequest{}, false
	}
	var request containerRequest
	if json.Unmarshal(body, &request) != nil {
		return containerRequest{Kind: "invalid"}, true
	}
	return request, true
}

// answer serves one ask.
func (h *containerHost) answer(ctx context.Context, id string, request containerRequest) {
	if request.Kind == kindGitHubToken || request.Kind == kindMCPTokens {
		done := containerDone{}
		if err := h.refresh(ctx, request.Kind); err != nil {
			done = containerDone{ExitCode: 1, Error: err.Error()}
		}
		h.finish(id, done)
		return
	}
	step, ok := runner.FindStep(h.request.Steps, request.Step)
	switch {
	case !ok:
		h.finish(id, containerDone{ExitCode: 1, Error: fmt.Sprintf("the run has no step %q", request.Step)})
	case request.Kind == kindStep && step.Image == "":
		h.finish(id, containerDone{ExitCode: 1, Error: fmt.Sprintf("step %s has no image of its own", step.Name)})
	case request.Kind == kindStep:
		h.finish(id, h.runStep(ctx, id, step, request.Env))
	case request.Kind == kindServices && len(step.Services) > 0:
		h.startServices(ctx, id, step)
	default:
		h.finish(id, containerDone{ExitCode: 1, Error: "the runner could not read what the step asked for"})
	}
}

// finish writes done.json, all at once.
func (h *containerHost) finish(id string, done containerDone) {
	body, err := json.Marshal(done)
	if err != nil {
		return
	}
	h.writeOnce(path.Join(containersDirectory, id, doneFile), body)
}

// writeOnce writes a file the sandbox must not have made already, then moves
// it into place, so the sandbox never reads part of it.
func (h *containerHost) writeOnce(name string, body []byte) {
	temporary := name + ".runner"
	file, err := h.exchange.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return
	}
	_, writeErr := file.Write(body)
	if file.Close() != nil || writeErr != nil {
		return
	}
	_ = h.exchange.Rename(temporary, name)
}

// createOutput makes a file the runner writes a step's output to.
func (h *containerHost) createOutput(id, name string) (*os.File, error) {
	return h.exchange.OpenFile(path.Join(containersDirectory, id, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
}

// gone reports whether the asker no longer needs its containers: it said
// stop, or stopped saying it is alive.
func (h *containerHost) gone(id string) bool {
	if info, err := h.exchange.Lstat(path.Join(containersDirectory, id, stopFile)); err == nil && info.Mode().IsRegular() {
		return true
	}
	info, err := h.exchange.Lstat(path.Join(containersDirectory, id, aliveFile))
	return err != nil || time.Since(info.ModTime()) > staleAfter
}

// imageAllowed checks an image a step or service names against this
// runner's allowed_images.
func (h *containerHost) imageAllowed(image string) error {
	if err := config.ValidImage(image); err != nil {
		return err
	}
	if !config.ImageAllowed(h.cfg.AllowedImages, image) {
		return fmt.Errorf("the image %s is not in this runner's docker.allowed_images", image)
	}
	return nil
}

// containerName names a container of the run.
func (h *containerHost) containerName(id string, parts ...string) string {
	return containerNamePrefix + h.runID + "-" + strings.Join(append([]string{id[:8]}, parts...), "-")
}

// runStep runs a step in its image, as the job's container would have: the
// same mounts, limits and user, the environment the sandbox sent, and the
// runner's secrets. Its output goes to the ask's stdout and stderr.
func (h *containerHost) runStep(ctx context.Context, id string, step runner.Step, environment []string) containerDone {
	if err := h.imageAllowed(step.Image); err != nil {
		return containerDone{ExitCode: 1, Error: err.Error()}
	}
	h.mu.Lock()
	overrides := maps.Clone(h.secrets)
	secretArgs := slices.Clone(h.secretArgs)
	h.mu.Unlock()
	var envArgs []string
	for _, entry := range environment {
		name, value, found := strings.Cut(entry, "=")
		if !found || !environmentName.MatchString(name) || strings.ContainsRune(value, 0) || name == "PATH" {
			continue
		}
		if _, secret := overrides[name]; secret {
			continue
		}
		envArgs = append(envArgs, "-e", name)
		overrides[name] = value
	}
	overrides["MACHINIST_STEP_RUN"] = step.Run
	name := h.containerName(id, roleStep)
	args := []string{"run", "--rm", "-i", "--name", name}
	args = append(args, h.connector.labels(h.runID, roleStep)...)
	args = append(args, hardened(h.cfg, h.user)...)
	args = append(args, h.networks()...)
	args = append(args, jobMounts(h.dirs)...)
	args = append(args, h.connector.Tools.mounts()...)
	args = append(args, envArgs...)
	args = append(args, h.runnerArgs...)
	args = append(args, secretArgs...)
	args = append(args, "-e", "MACHINIST_STEP_RUN", "--entrypoint", "sh", step.Image, "-c", stepScript)

	h.connector.pullFirst(ctx, step.Image)
	stdin, _, err := openRegularFileInRoot(h.exchange, path.Join(containersDirectory, id, stdinFile))
	if err != nil {
		return containerDone{ExitCode: 1, Error: "the step's input is missing"}
	}
	defer stdin.Close()
	stdout, err := h.createOutput(id, stdoutFile)
	if err != nil {
		return containerDone{ExitCode: 1, Error: "the step's output could not be kept"}
	}
	defer stdout.Close()
	stderr, err := h.createOutput(id, stderrFile)
	if err != nil {
		return containerDone{ExitCode: 1, Error: "the step's output could not be kept"}
	}
	defer stderr.Close()

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	process, err := h.connector.startStep(runCtx, mergeEnv(h.connector.baseEnv(), overrides), stdin, stdout, stderr, args...)
	if err != nil {
		return containerDone{ExitCode: 1, Error: fmt.Sprintf("start the step's container: %v", err)}
	}
	waited := make(chan error, 1)
	go func() { waited <- process.Wait() }()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case err := <-waited:
			return exitOf(err)
		case <-ctx.Done():
		case <-ticker.C:
			if !h.gone(id) {
				continue
			}
		}
		// Cancelled, timed out or abandoned: remove the container.
		_, _ = h.connector.removeContainer(name)
		select {
		case <-waited:
		case <-time.After(h.connector.cancelGraceOrDefault()):
			_ = process.Kill()
			<-waited
		}
		return containerDone{ExitCode: 1, Error: "the step's container was stopped"}
	}
}

// refresh gets the run a fresh token of kind from the control plane, gives it
// to the containers of steps that start from now on, and puts it in the job's
// container with docker exec, in the docker CLI's environment, so it never
// touches disk.
func (h *containerHost) refresh(ctx context.Context, kind string) error {
	if !slices.Contains(strings.Split(refreshes(h.request), ","), kind) {
		return fmt.Errorf("the runner cannot get this run a fresh %s", kind)
	}
	var name, value string
	switch kind {
	case kindGitHubToken:
		token, err := h.request.RefreshToken(ctx)
		if err == nil && (token == "" || strings.ContainsAny(token, "\r\n\x00")) {
			err = errors.New("the control plane sent no usable token")
		}
		if err != nil {
			return fmt.Errorf("get a fresh token for the run: %w", err)
		}
		entries, err := runner.HostEnvironment(token, h.request.Repository)
		if err != nil {
			return err
		}
		h.mu.Lock()
		for _, entry := range entries {
			key, entryValue, _ := strings.Cut(entry, "=")
			h.secrets[key] = entryValue
		}
		h.mu.Unlock()
		name, value = "GH_TOKEN", token
	case kindMCPTokens:
		fresh, err := h.request.RefreshMCPTokens(ctx)
		if err != nil {
			return fmt.Errorf("get fresh MCP tokens for the run: %w", err)
		}
		h.mu.Lock()
		for server, token := range fresh {
			if _, ok := h.mcpTokens[server]; ok && token != "" {
				h.mcpTokens[server] = token
			}
		}
		body, err := json.Marshal(h.mcpTokens)
		if err == nil {
			h.secrets[protocol.MCPTokensEnv] = string(body)
		}
		h.mu.Unlock()
		if err != nil {
			return err
		}
		name, value = protocol.MCPTokensEnv, string(body)
	}
	args := []string{"exec", "--user", h.user, "-e", name, h.job, "machinist", "sandbox", "tokens"}
	env := mergeEnv(h.connector.baseEnv(), map[string]string{name: value})
	if _, err := h.connector.command(ctx, env, maxDiagnosticBytes, args...); err != nil {
		return fmt.Errorf("hand the job its fresh %s: %w", kind, err)
	}
	return nil
}

// exitOf is how a step's docker run ended.
func exitOf(err error) containerDone {
	if err == nil {
		return containerDone{}
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() > 0 {
		return containerDone{ExitCode: exit.ExitCode()}
	}
	return containerDone{ExitCode: 1, Error: err.Error()}
}

// networks are the networks a step's container joins: the runner's, and the
// job's own once a step has started services.
func (h *containerHost) networks() []string {
	h.mu.Lock()
	jobNetwork := h.network
	h.mu.Unlock()
	if jobNetwork == "" {
		if h.cfg.Network != "" {
			return []string{"--network=" + h.cfg.Network}
		}
		return nil
	}
	return []string{"--network=" + cmp.Or(h.cfg.Network, "bridge"), "--network=" + jobNetwork}
}

// jobNetwork makes the job's network the first time a step asks for
// services, and joins the job's container to it. It is internal: services
// reach each other and the job, and nothing else.
func (h *containerHost) jobNetwork(ctx context.Context) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.network != "" {
		return h.network, nil
	}
	name := containerNamePrefix + h.runID
	create := []string{"network", "create", "--internal"}
	create = append(create, h.connector.labels(h.runID, "")...)
	if _, err := h.connector.command(ctx, nil, maxDiagnosticBytes, append(create, name)...); err != nil {
		return "", fmt.Errorf("make the job's network: %w", err)
	}
	if _, err := h.connector.command(ctx, nil, maxDiagnosticBytes, "network", "connect", name, h.job); err != nil {
		_, _ = h.connector.command(context.Background(), nil, maxDiagnosticBytes, "network", "rm", name)
		return "", fmt.Errorf("join the job to its network: %w", err)
	}
	h.network = name
	return name, nil
}

// startServices starts a step's services on the job's network, answers, then
// keeps them until the asker says stop or is gone, and removes them.
func (h *containerHost) startServices(ctx context.Context, id string, step runner.Step) {
	var started []string
	remove := func() {
		for _, name := range started {
			_, _ = h.connector.removeContainer(name)
		}
		h.writeOnce(path.Join(containersDirectory, id, stoppedFile), nil)
	}
	fail := func(err error) {
		h.finish(id, containerDone{ExitCode: 1, Error: err.Error()})
		remove()
	}
	for _, service := range step.Services {
		if err := h.imageAllowed(service.Image); err != nil {
			fail(fmt.Errorf("service %s: %w", service.Name, err))
			return
		}
	}
	network, err := h.jobNetwork(ctx)
	if err != nil {
		fail(err)
		return
	}
	for _, service := range step.Services {
		h.connector.pullFirst(ctx, service.Image)
		name := h.containerName(id, roleService, service.Name)
		args, env := h.serviceArgs(name, network, service)
		if _, err := h.connector.command(ctx, env, maxDiagnosticBytes, args...); err != nil {
			fail(fmt.Errorf("start service %s: %w", service.Name, err))
			return
		}
		started = append(started, name)
	}
	h.finish(id, containerDone{})
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for !h.gone(id) {
		select {
		case <-ctx.Done():
			remove()
			return
		case <-ticker.C:
		}
	}
	remove()
}

// serviceArgs is the docker run of a service. A service runs its image as the
// image says, often as root to set up its data, so it keeps Docker's default
// capabilities; it gets no secrets, the job's limits, and only the job's
// network, which reaches nothing else.
func (h *containerHost) serviceArgs(name, network string, service runner.Service) ([]string, []string) {
	args := []string{"run", "-d", "--name", name}
	args = append(args, h.connector.labels(h.runID, roleService)...)
	args = append(args, "--security-opt=no-new-privileges")
	args = append(args, limits(h.cfg)...)
	args = append(args, "--network="+network, "--network-alias", service.Name)
	if service.Workspace {
		args = append(args, "-v", h.dirs.Workspace+":"+WorkDirectory+"/workspace:ro", "-w", WorkDirectory+"/workspace")
	}
	overrides := map[string]string{}
	for _, key := range slices.Sorted(maps.Keys(service.Env)) {
		args = append(args, "-e", key)
		overrides[key] = service.Env[key]
	}
	if service.Run != "" {
		args = append(args, "--entrypoint", "sh", service.Image, "-c", service.Run)
	} else {
		args = append(args, service.Image)
	}
	return args, mergeEnv(h.connector.baseEnv(), overrides)
}

// cleanUpRun removes every container the run's steps asked for, with its
// anonymous volumes, and the job's network, whatever is left once the job's container is gone.
func (c Connector) cleanUpRun(runID string) {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	out, err := c.command(ctx, nil, 1<<20, "ps", "-aq", "--filter", "label="+managedByLabel, "--filter", "label=machinist.run-id="+runID, "--filter", "label="+roleLabel)
	if err == nil {
		for _, container := range strings.Fields(string(out)) {
			_, _ = c.command(ctx, nil, maxDiagnosticBytes, "rm", "-f", "-v", container)
		}
	}
	_, _ = c.command(ctx, nil, maxDiagnosticBytes, "network", "rm", containerNamePrefix+runID)
}

// startStep starts docker run for a step in its own image.
func (c Connector) startStep(ctx context.Context, env []string, stdin io.Reader, stdout, stderr io.Writer, args ...string) (containerProcess, error) {
	if c.startStepContainer != nil {
		return c.startStepContainer(ctx, env, stdin, stdout, stderr, args...)
	}
	cmd := exec.Command("docker", args...)
	cmd.Env = env
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &execProcess{cmd: cmd, stderr: &cappedBuffer{limit: maxDiagnosticBytes}}, nil
}

func (c Connector) cancelGraceOrDefault() time.Duration {
	if c.cancelGrace > 0 {
		return c.cancelGrace
	}
	return defaultCancelGrace
}
