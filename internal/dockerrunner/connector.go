package dockerrunner

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/forge"
	"github.com/owainlewis/machinist/internal/githubapp"
	"github.com/owainlewis/machinist/internal/harness"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
)

const (
	defaultSetupAllowance = 2 * time.Minute
	defaultCancelGrace    = 5 * time.Second
	defaultStopGrace      = 30 * time.Second
	cleanupTimeout        = 30 * time.Second
	runtimeCheckTimeout   = 30 * time.Second
	probeTimeout          = 30 * time.Second
	defaultTailInterval   = 100 * time.Millisecond
	maxResultBytes        = 1<<20 + 3*protocol.MaxPatchBytes
	maxEventLineBytes     = 1 << 20
	maxDiagnosticBytes    = 4096
	defaultNonRootUID     = 1000
	defaultNonRootGID     = 1000
	containerNamePrefix   = "machinist-"
	managedByLabel        = "machinist.managed-by=machinist"
	runnerIDLabel         = "machinist.runner-id"
	roleLabel             = "machinist.role"
)

// RunDirs holds the isolated per-run host directories mounted into a container.
type RunDirs struct {
	Workspace string
	Control   string
	Home      string
	Tmp       string
	Exchange  string
}

type containerProcess interface {
	Wait() error
	Kill() error
	Stderr() string
}

type execProcess struct {
	cmd    *exec.Cmd
	stderr *cappedBuffer
}

func (p *execProcess) Wait() error { return p.cmd.Wait() }

func (p *execProcess) Kill() error {
	if p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Kill()
}

func (p *execProcess) Stderr() string { return strings.TrimSpace(p.stderr.String()) }

// Connector runs each job in its own hardened, ephemeral Docker container.
type Connector struct {
	Config config.Docker
	// Env names the host environment variables forwarded to each container.
	Env []string
	// RunnerID scopes container labels and startup orphan sweeps to this runner
	// instance so co-located Docker runners never affect each other's containers.
	RunnerID string
	// Tools are lent to every container a job's steps run in; see Tools.
	Tools Tools
	// Log is the runner's log, for what it does beside a run, such as
	// pulling an image.
	Log io.Writer

	// Test hooks. Production code leaves these nil.
	runCmd         func(ctx context.Context, env []string, limit int, args ...string) ([]byte, error)
	startContainer func(env []string, args ...string) (containerProcess, error)
	// startStepContainer starts a step's own container; see startStep.
	startStepContainer func(ctx context.Context, env []string, stdin io.Reader, stdout, stderr io.Writer, args ...string) (containerProcess, error)
	getenv             func(string) string
	hostEnv            func() []string
	goos               string
	user               func() (string, int, int)
	tailInterval       time.Duration
	setupAllowance     time.Duration
	cancelGrace        time.Duration
	stopGrace          time.Duration
}

func (c Connector) getEnv(name string) string {
	if c.getenv != nil {
		return c.getenv(name)
	}
	return os.Getenv(name)
}

func (c Connector) baseEnv() []string {
	if c.hostEnv != nil {
		return c.hostEnv()
	}
	return os.Environ()
}

func (c Connector) osName() string {
	if c.goos != "" {
		return c.goos
	}
	return runtime.GOOS
}

func (c Connector) containerUser() (string, int, int) {
	if c.user != nil {
		return c.user()
	}
	return defaultContainerUser()
}

func defaultContainerUser() (string, int, int) {
	uid, gid := os.Getuid(), os.Getgid()
	if uid <= 0 {
		return fmt.Sprintf("%d:%d", defaultNonRootUID, defaultNonRootGID), defaultNonRootUID, defaultNonRootGID
	}
	return fmt.Sprintf("%d:%d", uid, gid), uid, gid
}

func (c Connector) command(ctx context.Context, env []string, limit int, args ...string) ([]byte, error) {
	if c.runCmd != nil {
		return c.runCmd(ctx, env, limit, args...)
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	if env != nil {
		cmd.Env = env
	}
	var out bytes.Buffer
	cmd.Stdout = &limitedWriter{writer: &out, remaining: limit}
	var stderr cappedBuffer
	stderr.limit = maxDiagnosticBytes
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("docker command interrupted: %w", ctx.Err())
		}
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return nil, fmt.Errorf("%w: %s", err, detail)
		}
		return nil, err
	}
	return out.Bytes(), nil
}

func (c Connector) startRun(env []string, args ...string) (containerProcess, error) {
	if c.startContainer != nil {
		return c.startContainer(env, args...)
	}
	cmd := exec.Command("docker", args...)
	cmd.Env = env
	stderr := &cappedBuffer{limit: maxDiagnosticBytes}
	cmd.Stdout = io.Discard
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &execProcess{cmd: cmd, stderr: stderr}, nil
}

// CheckRuntime verifies that Docker is reachable and, when docker.runtime is
// configured, that Docker reports that runtime installed. When runtime is unset
// on Linux, it logs a note that vanilla runc is in use and mentions runsc.
func (c Connector) CheckRuntime(ctx context.Context, log io.Writer) error {
	cfg := c.Config.WithDefaults()
	if err := cfg.Validate(); err != nil {
		return err
	}
	checkCtx, cancel := context.WithTimeout(ctx, runtimeCheckTimeout)
	defer cancel()
	out, err := c.command(checkCtx, nil, 1<<20, "info", "--format", "{{json .Runtimes}}")
	if err != nil {
		return fmt.Errorf("docker is not ready: %w (ensure the Docker daemon is running and accessible)", err)
	}
	var runtimes map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(out), &runtimes); err != nil {
		return fmt.Errorf("parse docker runtimes from docker info: %w", err)
	}
	if cfg.Runtime != "" {
		if _, ok := runtimes[cfg.Runtime]; !ok {
			available := make([]string, 0, len(runtimes))
			for name := range runtimes {
				available = append(available, name)
			}
			slices.Sort(available)
			availText := "none"
			if len(available) > 0 {
				availText = strings.Join(available, ", ")
			}
			if cfg.Runtime == "runsc" {
				return fmt.Errorf("docker runtime %q is not installed (available runtimes: %s); install gVisor (runsc) and register it in /etc/docker/daemon.json", cfg.Runtime, availText)
			}
			return fmt.Errorf("docker runtime %q is not installed (available runtimes: %s)", cfg.Runtime, availText)
		}
		return nil
	}
	if c.osName() == "linux" && log != nil {
		fmt.Fprintln(log, "machinist: note: Docker runner using default runtime (runc); set docker.runtime: runsc (gVisor) for stronger isolation on untrusted repositories")
	}
	return nil
}

// ProbeHarnesses inspects the configured Docker image in a locked-down
// ephemeral container to discover which supported coding harnesses are
// installed on PATH.
func (c Connector) ProbeHarnesses(ctx context.Context) ([]string, error) {
	cfg := c.Config.WithDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	user, _, _ := c.containerUser()
	names := harness.Names()
	script := fmt.Sprintf(`for h in %s; do if command -v "$h" >/dev/null 2>&1; then printf '%%s\n' "$h"; fi; done`, strings.Join(names, " "))
	args := []string{
		"run",
		"--rm",
		"--user", user,
		"--read-only",
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges",
		"--pids-limit=64",
		"--memory=256m",
		"--network=none",
	}
	if cfg.Runtime != "" {
		args = append(args, "--runtime="+cfg.Runtime)
	}
	args = append(args, c.Tools.mounts()...)
	args = append(args, "--entrypoint", "sh", cfg.Image, "-c", script)
	out, err := c.command(probeCtx, nil, 64<<10, args...)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	found := []string{}
	for _, line := range strings.Split(string(out), "\n") {
		name := strings.TrimSpace(line)
		if _, ok := harness.Find(name); !ok {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		found = append(found, name)
	}
	slices.Sort(found)
	return found, nil
}

// RunnerID derives a deterministic, host-local identifier for a Docker runner
// from its data directory so co-located runners scope orphan cleanup to their
// own containers.
func RunnerID(dataDirectory string) string {
	trimmed := strings.TrimSpace(dataDirectory)
	if trimmed == "" {
		return ""
	}
	if abs, err := filepath.Abs(trimmed); err == nil {
		trimmed = abs
	} else {
		trimmed = filepath.Clean(trimmed)
	}
	sum := sha256.Sum256([]byte(trimmed))
	return hex.EncodeToString(sum[:12])
}

// ContainerName returns the deterministic Docker container name for a run ID.
func ContainerName(runID string) string {
	return containerNamePrefix + runID
}

// BuildRunArgs assembles the hardened docker run argument list and the process
// environment for the docker CLI. Secret values (GH_TOKEN, configured env vars,
// and proxy URLs with embedded credentials) are passed via process environment
// with bare "-e NAME" flags so they never appear in argv.
func (c Connector) BuildRunArgs(containerName string, dirs RunDirs, token, user string) ([]string, []string) {
	return c.buildRunArgs(containerName, dirs, token, "", user, "")
}

// buildRunArgs is BuildRunArgs for a run that may carry MCP access tokens,
// as the JSON protocol.MCPTokensEnv holds. They go in the process environment
// like GH_TOKEN, never in argv or on disk. refresh names the kinds of token
// the runner hands the job fresh ones of, as RefreshVariable holds them.
func (c Connector) buildRunArgs(containerName string, dirs RunDirs, token, mcpTokens, user, refresh string) ([]string, []string) {
	cfg := c.Config.WithDefaults()
	args := []string{"run", "--rm", "--name", containerName}
	args = append(args, c.labels(strings.TrimPrefix(containerName, containerNamePrefix), "")...)
	args = append(args, hardened(cfg, user)...)
	if cfg.Network != "" {
		args = append(args, "--network="+cfg.Network)
	}
	args = append(args, jobMounts(dirs)...)
	args = append(args, c.Tools.mounts()...)
	args = append(args, "-v", dirs.Exchange+":"+ExchangeDirectory+":rw")
	args = append(args, "--tmpfs", tokenMount(user))
	args = append(args, jobEnvironment()...)
	if refresh != "" {
		args = append(args, "-e", RefreshVariable+"="+refresh)
	}

	runnerArgs, overrides, names := c.runnerEnvironment(cfg)
	args = append(args, runnerArgs...)
	if token != "" {
		args = append(args, "-e", "GH_TOKEN")
		overrides["GH_TOKEN"] = token
	}
	if mcpTokens != "" {
		args = append(args, "-e", protocol.MCPTokensEnv)
		overrides[protocol.MCPTokensEnv] = mcpTokens
	}
	// The sandbox leaves these out of a step's environment it hands to
	// another container, which gets them from here instead. A step in the
	// job's own image runs in the job's container.
	args = append(args, "-e", HostEnvVariable+"="+strings.Join(names, ","), "-e", JobImageVariable+"="+cfg.Image)

	args = append(args, "--entrypoint", "machinist", cfg.Image, "sandbox", "docker")
	return args, mergeEnv(c.baseEnv(), overrides)
}

// tokenMount is the in-memory TokenDirectory that fresh tokens go in, which
// only the job's user may read.
func tokenMount(user string) string {
	options := TokenDirectory + ":rw,noexec,nosuid,nodev,size=1m,mode=0700"
	if uid, gid, ok := strings.Cut(user, ":"); ok {
		options += ",uid=" + uid + ",gid=" + gid
	}
	return options
}

// labels mark a container as this runner's, for the run, so a sweep finds
// what a crashed runner left. role tells a step's or a service's container
// from the job's own.
func (c Connector) labels(runID, role string) []string {
	labels := []string{"--label", managedByLabel, "--label", "machinist.run-id=" + runID}
	if runnerID := strings.TrimSpace(c.RunnerID); runnerID != "" {
		labels = append(labels, "--label", runnerIDLabel+"="+runnerID)
	}
	if role != "" {
		labels = append(labels, "--label", roleLabel+"="+role)
	}
	return labels
}

// hardened are the limits of every container a job's steps run in.
func hardened(cfg config.Docker, user string) []string {
	args := []string{
		"--user", user,
		"--read-only",
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges",
	}
	args = append(args, limits(cfg)...)
	return args
}

// limits caps a container's processes, memory and CPU, and picks the
// runtime.
func limits(cfg config.Docker) []string {
	args := []string{
		"--pids-limit=" + strconv.Itoa(cfg.PIDsLimit),
		"--memory=" + cfg.Memory,
		"--cpus=" + strconv.FormatFloat(cfg.CPUs, 'f', -1, 64),
	}
	if cfg.Runtime != "" {
		args = append(args, "--runtime="+cfg.Runtime)
	}
	return args
}

// jobMounts are the run's own directories, at the same paths in every
// container its steps run in.
func jobMounts(dirs RunDirs) []string {
	return []string{
		"-v", dirs.Workspace + ":" + WorkDirectory + "/workspace:rw",
		"-v", dirs.Control + ":" + WorkDirectory + "/control:rw",
		"-v", dirs.Home + ":" + HomeDirectory + ":rw",
		"-v", dirs.Tmp + ":/tmp:rw",
		"-w", WorkDirectory + "/workspace",
	}
}

// jobEnvironment is what the job's container sets for its steps.
func jobEnvironment() []string {
	return []string{
		"-e", "HOME=" + HomeDirectory,
		"-e", "CODEX_HOME=" + HomeDirectory + "/.codex",
		"-e", "TMPDIR=/tmp",
		"-e", "GIT_CONFIG_GLOBAL=/dev/null",
		"-e", "GIT_CONFIG_NOSYSTEM=1",
		"-e", "GIT_TERMINAL_PROMPT=0",
	}
}

// runnerEnvironment passes the proxy settings and the variables runner.yaml
// names. Values that may be secret go in the docker process's environment,
// as bare -e NAME, so they never appear in argv: overrides holds them.
// names lists every variable it passes this way.
func (c Connector) runnerEnvironment(cfg config.Docker) (args []string, overrides map[string]string, names []string) {
	overrides = map[string]string{}
	if cfg.ProxyURL != "" {
		parsed, err := url.Parse(cfg.ProxyURL)
		if err == nil && parsed.User != nil {
			for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
				args = append(args, "-e", key)
				overrides[key] = cfg.ProxyURL
				names = append(names, key)
			}
		} else {
			args = append(args,
				"-e", "HTTP_PROXY="+cfg.ProxyURL,
				"-e", "HTTPS_PROXY="+cfg.ProxyURL,
				"-e", "http_proxy="+cfg.ProxyURL,
				"-e", "https_proxy="+cfg.ProxyURL,
			)
		}
		args = append(args,
			"-e", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
			"-e", "DISABLE_AUTOUPDATER=1",
		)
	}
	seenEnv := map[string]struct{}{"GH_TOKEN": {}, "GITHUB_TOKEN": {}, protocol.MCPTokensEnv: {}}
	for _, name := range c.Env {
		if _, dup := seenEnv[name]; dup {
			continue
		}
		seenEnv[name] = struct{}{}
		if value := c.getEnv(name); value != "" {
			args = append(args, "-e", name)
			overrides[name] = value
			names = append(names, name)
		}
	}
	return args, overrides, names
}

func mergeEnv(base []string, overrides map[string]string) []string {
	env := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		name, _, _ := strings.Cut(entry, "=")
		if _, replaced := overrides[name]; replaced {
			continue
		}
		env = append(env, entry)
	}
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		env = append(env, k+"="+overrides[k])
	}
	return env
}

func stateFor(ctx context.Context) runner.State {
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return runner.StateCancelled
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return runner.StateTimedOut
	}
	return runner.StateFailed
}

// Execute runs one request in an ephemeral, hardened Docker container, streams
// live events from the mounted exchange directory to dataDirectory/runs/<id>,
// and cleans up both the container and isolated per-run host directories.
func (c Connector) Execute(ctx context.Context, request runner.RunRequest, dataDirectory string) runner.RunResult {
	failure := func(err error) runner.RunResult {
		return runner.RunResult{State: stateFor(ctx), Error: err.Error()}
	}
	if !runner.ValidRunID(request.RunID) {
		return failure(fmt.Errorf("invalid run ID %q", request.RunID))
	}
	cfg := c.Config.WithDefaults()
	if err := cfg.Validate(); err != nil {
		return failure(err)
	}
	// The control plane sends a project's image only to a runner that
	// allows it; check again, since this runner's file is what decides.
	if request.Image != "" {
		if err := config.ValidImage(request.Image); err != nil {
			return failure(fmt.Errorf("the project's image: %w", err))
		}
		if !config.ImageAllowed(cfg.AllowedImages, request.Image) {
			return failure(fmt.Errorf("the project's image %s is not in this runner's docker.allowed_images", request.Image))
		}
	}
	timeout := time.Duration(request.TimeoutMillis) * time.Millisecond
	if timeout <= 0 {
		timeout = time.Hour
	}
	// A container asks this runner for a fresh token before each step, which
	// gets one from the control plane. Without a way to get one, the GitHub App
	// token the run starts with must last the whole run. An Azure DevOps run's
	// token is a personal access token, which lasts.
	refresh := refreshes(request)
	if request.GitHubToken != "" && request.RefreshToken == nil && forge.ProviderOf(request.Repository) == forge.GitHub && timeout > githubapp.TokenLifetime {
		return failure(fmt.Errorf("the run timeout of %s is longer than the one GitHub App token a Docker run keeps, which lasts %s; set the preset's timeout or run_timeout to %s or less", timeout, githubapp.TokenLifetime, githubapp.TokenLifetime))
	}
	token, err := runner.RunToken(request, c.getEnv("GH_TOKEN"))
	if err != nil {
		return failure(err)
	}
	if ctx.Err() != nil {
		return failure(ctx.Err())
	}

	root := filepath.Join(dataDirectory, "work", request.RunID)
	dirs, user, err := c.prepareRunDirs(root)
	if err != nil {
		return failure(err)
	}
	defer os.RemoveAll(root)

	exchangeRoot, err := os.OpenRoot(dirs.Exchange)
	if err != nil {
		return failure(fmt.Errorf("open exchange root: %w", err))
	}
	defer exchangeRoot.Close()

	// Strip the tokens before writing request.json so they never touch disk.
	storedRequest := request
	storedRequest.GitHubToken = ""
	storedRequest.MCPTokens = nil
	mcpTokens := ""
	if len(request.MCPTokens) > 0 {
		body, err := json.Marshal(request.MCPTokens)
		if err != nil {
			return failure(fmt.Errorf("encode MCP tokens: %w", err))
		}
		mcpTokens = string(body)
	}
	requestBody, err := json.Marshal(storedRequest)
	if err != nil {
		return failure(fmt.Errorf("encode run request: %w", err))
	}
	if err := os.WriteFile(filepath.Join(dirs.Exchange, "request.json"), requestBody, 0o600); err != nil {
		return failure(fmt.Errorf("write run request: %w", err))
	}
	if os.Getuid() == 0 {
		_, uid, gid := c.containerUser()
		_ = os.Chown(filepath.Join(dirs.Exchange, "request.json"), uid, gid)
	}

	allowance := c.setupAllowance
	if allowance <= 0 {
		allowance = defaultSetupAllowance
	}
	cancelGrace := c.cancelGrace
	if cancelGrace <= 0 {
		cancelGrace = defaultCancelGrace
	}
	stopGrace := c.stopGrace
	if stopGrace <= 0 {
		stopGrace = defaultStopGrace
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout+allowance)
	defer cancel()

	containerName := ContainerName(request.RunID)
	runConnector := c
	if strings.TrimSpace(runConnector.RunnerID) == "" && dataDirectory != "" {
		runConnector.RunnerID = RunnerID(dataDirectory)
	}
	if request.Image != "" {
		runConnector.Config.Image = request.Image
	}
	args, cmdEnv := runConnector.buildRunArgs(containerName, dirs, token, mcpTokens, user, refresh)
	c.pullFirst(runCtx, runConnector.Config.Image)
	if runCtx.Err() != nil {
		return failure(runCtx.Err())
	}

	relEvents := path.Join("runtime", "runs", request.RunID, "events.jsonl")
	dstEvents := filepath.Join(dataDirectory, "runs", request.RunID, "events.jsonl")
	stopTail := c.startEventTailer(exchangeRoot, relEvents, dstEvents)

	// A step in an image of its own, and a step's services, run in
	// containers beside the job's, which the job asks this runner for, as it
	// does for fresh tokens.
	stopHost := func() {}
	if needed(request) || refresh != "" {
		host, err := runConnector.newContainerHost(request, dirs, user, containerName, token, mcpTokens, exchangeRoot)
		if err != nil {
			stopTail()
			return failure(err)
		}
		hostCtx, stopServing := context.WithCancel(context.Background())
		served := make(chan struct{})
		go func() {
			defer close(served)
			host.serve(hostCtx)
		}()
		stopHost = func() {
			stopServing()
			<-served
			runConnector.cleanUpRun(request.RunID)
		}
	}
	defer func() { stopHost() }()

	proc, err := c.startRun(cmdEnv, args...)
	if err != nil {
		stopTail()
		return failure(fmt.Errorf("start docker container: %w", err))
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- proc.Wait()
	}()
	stopPause := passPause(request.PauseRequested, dirs.Exchange)
	defer stopPause()

	var waitErr error
	select {
	case waitErr = <-waitDone:
	case <-runCtx.Done():
		// Ask the run to stop first, so it can save a checkpoint and write its
		// result, as a run on a local runner does. docker stop kills the
		// container if it has not stopped within the grace period.
		c.stopContainer(containerName, stopGrace)
		removed, rmErr := c.removeContainer(containerName)
		killed := false
		select {
		case <-waitDone:
		case <-time.After(cancelGrace):
			killed = true
			_ = proc.Kill()
			<-waitDone
		}
		if killed || (!removed && rmErr == nil) {
			if _, retryErr := c.removeContainer(containerName); retryErr != nil {
				rmErr = retryErr
			} else if killed {
				rmErr = nil
			}
		}
		stopTail()
		errText := runCtx.Err().Error()
		if errors.Is(runCtx.Err(), context.Canceled) {
			errText = "run cancelled"
		} else if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			errText = fmt.Sprintf("docker container exceeded timeout %s", timeout+allowance)
		}
		if rmErr != nil {
			errText = strings.TrimSpace(errText + " " + rmErr.Error())
		}
		if result, readErr := readResultFile(exchangeRoot, "result.json"); readErr == nil {
			// The run stopped in time and said what it did: keep its stages
			// and checkpoint, but it ended because it was told to.
			result.State = stateFor(runCtx)
			if result.Error == "" || rmErr != nil {
				result.Error = errText
			}
			return result
		}
		return runner.RunResult{State: stateFor(runCtx), Error: errText}
	}

	stopTail()

	result, readErr := readResultFile(exchangeRoot, "result.json")
	if readErr == nil {
		return result
	}
	// Container exited without producing result.json (e.g. OOM, image error,
	// or entrypoint failure). Ensure no container lingers and report cleanly.
	_, rmErr := c.removeContainer(containerName)
	var parts []string
	if waitErr != nil {
		parts = append(parts, fmt.Sprintf("docker run failed: %v", waitErr))
	} else {
		parts = append(parts, fmt.Sprintf("read sandbox result: %v", readErr))
	}
	detail := proc.Stderr()
	if detail != "" {
		parts = append(parts, detail)
	}
	if rmErr != nil {
		parts = append(parts, rmErr.Error())
	}
	if request.Image != "" && missingMachinist(detail) {
		parts = append(parts, fmt.Sprintf("the project's image %s has no machinist: turn docker.lend_tools back on, or build the image FROM the Machinist runner image", request.Image))
	}
	return runner.RunResult{State: stateFor(runCtx), Error: strings.Join(parts, ": ")}
}

// missingMachinist reports whether docker run failed because the image has no
// machinist to start, as an image not built on the runner image does.
func missingMachinist(stderr string) bool {
	return strings.Contains(stderr, `"machinist"`) && strings.Contains(stderr, "executable file not found")
}

func (c Connector) prepareRunDirs(root string) (RunDirs, string, error) {
	user, uid, gid := c.containerUser()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return RunDirs{}, "", fmt.Errorf("create run root: %w", err)
	}
	dirs := RunDirs{
		Workspace: filepath.Join(root, "workspace"),
		Control:   filepath.Join(root, "control"),
		Home:      filepath.Join(root, "home"),
		Tmp:       filepath.Join(root, "tmp"),
		Exchange:  filepath.Join(root, "exchange"),
	}
	for _, dir := range []string{dirs.Workspace, dirs.Control, dirs.Home, dirs.Tmp, dirs.Exchange} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return RunDirs{}, "", fmt.Errorf("create run directory %q: %w", dir, err)
		}
		if os.Getuid() == 0 {
			if err := os.Chown(dir, uid, gid); err != nil {
				return RunDirs{}, "", fmt.Errorf("chown run directory %q: %w", dir, err)
			}
		}
	}
	return dirs, user, nil
}

// SweepOrphans removes Docker containers left behind by a previous crashed
// instance of this runner. Containers are matched by both the Machinist
// management label and this connector's RunnerID label (plus the machinist-
// name prefix) so unrelated containers and sibling runners' containers are
// never touched. When RunnerID is empty, SweepOrphans is a no-op.
func (c Connector) SweepOrphans(ctx context.Context, log io.Writer) ([]string, error) {
	runnerID := strings.TrimSpace(c.RunnerID)
	if runnerID == "" {
		return nil, nil
	}
	listCtx, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	out, err := c.command(
		listCtx,
		nil,
		1<<20,
		"ps", "-a",
		"--filter", "label="+managedByLabel,
		"--filter", "label="+runnerIDLabel+"="+runnerID,
		"--format", "{{.Names}}",
	)
	if err != nil {
		return nil, fmt.Errorf("list orphaned docker containers: %w", err)
	}
	seen := make(map[string]struct{})
	var candidates []string
	for _, line := range strings.Split(string(out), "\n") {
		name := strings.TrimPrefix(strings.TrimSpace(line), "/")
		if !strings.HasPrefix(name, containerNamePrefix) || strings.ContainsAny(name, " \t\r\n") {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		candidates = append(candidates, name)
	}
	var removed []string
	var errs []error
	for _, name := range candidates {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		didRemove, rmErr := c.removeContainerContext(ctx, name)
		if rmErr != nil {
			errs = append(errs, rmErr)
			continue
		}
		if didRemove {
			removed = append(removed, name)
			if log != nil {
				fmt.Fprintf(log, "machinist: removed orphaned docker container %s\n", name)
			}
		}
	}
	return removed, errors.Join(errs...)
}

// stopContainer sends the container SIGTERM, and SIGKILL once grace has
// passed. A container that is already gone, or a daemon that does not answer,
// is left to removeContainer.
func (c Connector) stopContainer(name string, grace time.Duration) {
	seconds := max(int(grace.Round(time.Second)/time.Second), 1)
	ctx, cancel := context.WithTimeout(context.Background(), grace+cleanupTimeout)
	defer cancel()
	_, _ = c.command(ctx, nil, 64<<10, "stop", "-t", strconv.Itoa(seconds), name)
}

// removeContainer removes a container and the anonymous volumes its image
// declares, as a database's does. Named volumes stay.
func (c Connector) removeContainer(name string) (bool, error) {
	return c.removeContainerContext(context.Background(), name)
}

func (c Connector) removeContainerContext(ctx context.Context, name string) (bool, error) {
	cleanup, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	_, err := c.command(cleanup, nil, 64<<10, "rm", "-f", "-v", name)
	if err == nil {
		return true, nil
	}
	if strings.Contains(strings.ToLower(err.Error()), "no such container") {
		return false, nil
	}
	return false, fmt.Errorf("docker container %s may still be running; remove it with docker rm -f %s", name, name)
}

func openRegularFileInRoot(root *os.Root, relPath string) (*os.File, os.FileInfo, error) {
	file, err := root.OpenFile(relPath, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	fInfo, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	if !fInfo.Mode().IsRegular() {
		_ = file.Close()
		return nil, nil, fmt.Errorf("%s is not a regular file", relPath)
	}
	// os.Root blocks symlink escapes outside the root, while still permitting
	// intra-root symlinks. Verify each path component with Lstat so symlinks
	// inside the container-writable exchange directory are rejected outright.
	parts := strings.Split(relPath, "/")
	for i := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		info, err := root.Lstat(prefix)
		if err != nil {
			_ = file.Close()
			return nil, nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			_ = file.Close()
			return nil, nil, fmt.Errorf("%s traverses a symbolic link", relPath)
		}
		if i < len(parts)-1 {
			if !info.IsDir() {
				_ = file.Close()
				return nil, nil, fmt.Errorf("%s parent is not a directory", relPath)
			}
		} else {
			if !info.Mode().IsRegular() || !os.SameFile(info, fInfo) {
				_ = file.Close()
				return nil, nil, fmt.Errorf("%s changed or is not a regular file", relPath)
			}
		}
	}
	return file, fInfo, nil
}

func readResultFile(exchangeRoot *os.Root, relPath string) (runner.RunResult, error) {
	file, _, err := openRegularFileInRoot(exchangeRoot, relPath)
	if err != nil {
		return runner.RunResult{}, err
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, maxResultBytes+1))
	if err != nil {
		return runner.RunResult{}, err
	}
	if len(body) > maxResultBytes {
		return runner.RunResult{}, errors.New("sandbox result exceeds size limit")
	}
	var result runner.RunResult
	if err := json.Unmarshal(body, &result); err != nil {
		return runner.RunResult{}, err
	}
	return result, nil
}

// startEventTailer tails complete JSONL lines from relSrc inside exchangeRoot
// and appends them to dst while the container runs. Calling the returned stop
// function stops the background ticker and performs one final drain before
// returning.
func (c Connector) startEventTailer(exchangeRoot *os.Root, relSrc, dst string) func() {
	interval := c.tailInterval
	if interval <= 0 {
		interval = defaultTailInterval
	}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	var offset, written int64
	drain := func() {
		forwardEvents(exchangeRoot, relSrc, dst, &offset, &written)
	}
	go func() {
		defer close(doneCh)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				drain()
				return
			case <-ticker.C:
				drain()
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(stopCh)
			<-doneCh
		})
	}
}

func forwardEvents(exchangeRoot *os.Root, relSrc, dst string, offset, written *int64) {
	forwardEventsWithLimit(exchangeRoot, relSrc, dst, offset, written, runner.MaxEventLogBytes, maxEventLineBytes)
}

func forwardEventsWithLimit(exchangeRoot *os.Root, relSrc, dst string, offset, written *int64, maxBytes, maxLine int64) {
	if *written >= maxBytes {
		return
	}
	file, info, err := openRegularFileInRoot(exchangeRoot, relSrc)
	if err != nil {
		return
	}
	defer file.Close()
	if info.Size() <= *offset {
		return
	}
	if _, err := file.Seek(*offset, io.SeekStart); err != nil {
		return
	}
	remaining := maxBytes - *written
	limited := io.LimitReader(file, remaining+1)
	reader := bufio.NewReaderSize(limited, 64<<10)
	var batch bytes.Buffer
	nextOffset := *offset
	nextWritten := *written
	capped := false
	for {
		lineBudget := maxBytes - nextWritten
		if lineBudget <= 0 {
			capped = true
			break
		}
		if maxLine > 0 && lineBudget > maxLine {
			lineBudget = maxLine
		}
		line, complete, exceeded := readBoundedLine(reader, lineBudget)
		if exceeded {
			capped = true
			break
		}
		if !complete {
			// Incomplete trailing line or EOF: retry on the next tick.
			break
		}
		if !json.Valid(line) {
			nextOffset += int64(len(line))
			continue
		}
		if nextWritten+int64(len(line)) > maxBytes {
			capped = true
			break
		}
		batch.Write(line)
		nextOffset += int64(len(line))
		nextWritten += int64(len(line))
		if nextWritten >= maxBytes {
			capped = true
			break
		}
	}
	if batch.Len() == 0 {
		*offset = nextOffset
		if capped {
			*written = maxBytes
		}
		return
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	n, writeErr := out.Write(batch.Bytes())
	closeErr := out.Close()
	if writeErr == nil && closeErr == nil && n == batch.Len() {
		*offset = nextOffset
		if capped {
			*written = maxBytes
		} else {
			*written = nextWritten
		}
	}
}

func readBoundedLine(r *bufio.Reader, maxLen int64) (line []byte, complete bool, exceeded bool) {
	for {
		frag, err := r.ReadSlice('\n')
		if int64(len(line))+int64(len(frag)) > maxLen {
			return nil, false, true
		}
		line = append(line, frag...)
		switch {
		case err == nil:
			return line, true, false
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		default:
			return line, false, false
		}
	}
}

type limitedWriter struct {
	writer    io.Writer
	remaining int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if len(p) > w.remaining {
		return 0, errors.New("docker output limit exceeded")
	}
	n, err := w.writer.Write(p)
	w.remaining -= n
	return n, err
}

type cappedBuffer struct {
	mu    sync.Mutex
	limit int
	buf   bytes.Buffer
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len() < b.limit {
		take := min(len(p), b.limit-b.buf.Len())
		b.buf.Write(p[:take])
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// passPause makes the pause file in the run's exchange directory once
// paused says someone paused the job, so the run inside the container stops
// before its next step. The returned func stops the watch.
func passPause(paused func() bool, exchange string) func() {
	if paused == nil {
		return func() {}
	}
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(pollInterval * 10)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if !paused() {
					continue
				}
				if err := os.WriteFile(filepath.Join(exchange, runner.PauseFile), nil, 0o644); err == nil {
					return
				}
			}
		}
	}()
	return func() {
		close(done)
		<-stopped
	}
}
