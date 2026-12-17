package runner

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/forge"
	"github.com/owainlewis/machinist/internal/protocol"
)

// Gate pauses a run between steps for human approval.
type Gate struct {
	Message       string `json:"message"`
	TimeoutMillis int64  `json:"timeout_millis,omitempty"`
	Details       string `json:"details,omitempty"`
}

// Trigger starts a downstream preset as a linked child job when this step runs.
type Trigger struct {
	Preset string            `json:"preset"`
	Vars   map[string]string `json:"vars,omitempty"`
}

// Step is one shell command, approval gate, or downstream trigger of a preset.
// A command step runs with sh -c in the job's workspace. TimeoutMillis of zero
// means the rest of the run's time. IdleTimeoutMillis of zero means
// DefaultIdleTimeout.
//
// If, when set, is a condition (see internal/flow): the step runs only when it
// holds. ContinueOnError lets the run go on after a command step fails. Task
// is the control file an agent step works on instead of the prompt (Run
// already passes it), and Hide lists workspace paths taken out of the working
// tree while the step runs.
type Step struct {
	Name              string   `json:"name"`
	Run               string   `json:"run,omitempty"`
	Gate              *Gate    `json:"gate,omitempty"`
	Trigger           *Trigger `json:"trigger,omitempty"`
	TimeoutMillis     int64    `json:"timeout_millis,omitempty"`
	IdleTimeoutMillis int64    `json:"idle_timeout_millis,omitempty"`
	Harness           string   `json:"harness,omitempty"`
	Model             string   `json:"model,omitempty"`
	If                string   `json:"if,omitempty"`
	ContinueOnError   bool     `json:"continue_on_error,omitempty"`
	Task              string   `json:"task,omitempty"`
	// Prompt is added to the system prompt of the agents the step runs.
	Prompt string `json:"prompt,omitempty"`
	// Rules are the shared prompts the step's agents follow as their rules,
	// by name: prompts/<name>.md, in order. None means no rules.
	Rules []string `json:"rules,omitempty"`
	Hide  []string `json:"hide,omitempty"`
	// Parallel makes the step a group: its branches run side by side in the
	// workspace. A group has a name, and may have If and Hide; a branch is a
	// command step with no Hide and no Parallel of its own.
	Parallel []Step `json:"parallel,omitempty"`
	// Loop makes the step a loop: its steps run in turn until its condition
	// holds or it has run Max times.
	Loop *Loop `json:"loop,omitempty"`
	// Image, when set, is the container image a command step runs in,
	// instead of the job's. Only a runner with Containers can do it.
	Image string `json:"image,omitempty"`
	// Services are containers that start before a command step, on a
	// network only the job reaches, and stop after it.
	Services []Service `json:"services,omitempty"`
}

// Service is a container a step reaches by Name, such as a database, or the
// project's own backend run from the workspace.
type Service struct {
	// Name is the service's host name on the job's network.
	Name  string `json:"name"`
	Image string `json:"image"`
	// Run, when set, is a shell command the service runs instead of its
	// image's own.
	Run string `json:"run,omitempty"`
	// Env is the service's environment: plain settings, never secrets.
	Env map[string]string `json:"env,omitempty"`
	// Port, when set, is the TCP port that accepts connections once the
	// service is ready. The step waits for it, up to ReadyTimeoutMillis.
	Port               int   `json:"port,omitempty"`
	ReadyTimeoutMillis int64 `json:"ready_timeout_millis,omitempty"`
	// Workspace mounts the job's workspace, read-only, as the service's
	// working directory, so it can run what earlier steps built.
	Workspace bool `json:"workspace,omitempty"`
}

// DefaultServiceReadyTimeout is how long a step waits for a service's port
// when the service sets no ready timeout.
const DefaultServiceReadyTimeout = 2 * time.Minute

// Images lists, once each, the images the steps run in and their services
// use, groups' branches and loops' steps included.
func Images(steps []Step) []string {
	var images []string
	add := func(image string) {
		if image != "" && !slices.Contains(images, image) {
			images = append(images, image)
		}
	}
	for _, step := range Flatten(steps) {
		add(step.Image)
		for _, service := range step.Services {
			add(service.Image)
		}
	}
	return images
}

// Loop is a loop's steps and when it ends. Until is read after each time
// round; the steps are command steps.
type Loop struct {
	Max   int    `json:"max"`
	Until string `json:"until"`
	Steps []Step `json:"steps"`
}

// Budget is what one run may spend on agents. Zero is no limit.
type Budget struct {
	Tokens int64   `json:"tokens,omitempty"`
	Cost   float64 `json:"cost,omitempty"`
}

// RequiredFeatures lists the runner features the step needs. An older runner
// would ignore conditions and continue_on_error and run every step, and would
// give an agent the whole job and hide nothing.
func (s Step) RequiredFeatures() []string {
	var features []string
	if s.If != "" || s.ContinueOnError {
		features = append(features, protocol.FeatureControlFlow)
	}
	if s.Task != "" || len(s.Hide) > 0 {
		features = append(features, protocol.FeatureTaskAndHide)
	}
	if len(s.Parallel) > 0 {
		features = append(features, protocol.FeatureParallel)
	}
	if s.Loop != nil {
		features = append(features, protocol.FeatureLoops)
		if slices.ContainsFunc(s.Loop.Steps, func(step Step) bool { return step.Gate != nil }) {
			features = append(features, protocol.FeatureLoopGates)
		}
	}
	if s.Prompt != "" {
		features = append(features, protocol.FeatureStepPrompt)
	}
	if len(s.Rules) > 0 {
		features = append(features, protocol.FeatureRules)
	}
	if s.Image != "" {
		features = append(features, protocol.FeatureStepImages)
	}
	if len(s.Services) > 0 {
		features = append(features, protocol.FeatureServices)
	}
	for _, branch := range s.Body() {
		for _, feature := range branch.RequiredFeatures() {
			if !slices.Contains(features, feature) {
				features = append(features, feature)
			}
		}
	}
	return features
}

// Body is what a group or a loop holds: a group's branches, or a loop's
// steps. Any other step holds none.
func (s Step) Body() []Step {
	if s.Loop != nil {
		return s.Loop.Steps
	}
	return s.Parallel
}

// Flatten lists every step a run can start a command for or name: each step,
// with a group's branches or a loop's steps right after it.
func Flatten(steps []Step) []Step {
	var all []Step
	for _, step := range steps {
		all = append(all, step)
		all = append(all, step.Body()...)
	}
	return all
}

// TopStep finds the step at the top of steps that is name or holds it, as a
// group's branch or a loop's step, and returns its index, or -1.
func TopStep(steps []Step, name string) int {
	for index, step := range steps {
		if step.Name == name || slices.ContainsFunc(step.Body(), func(inner Step) bool { return inner.Name == name }) {
			return index
		}
	}
	return -1
}

// FindStep finds a step or a group's branch by name.
func FindStep(steps []Step, name string) (Step, bool) {
	for _, step := range Flatten(steps) {
		if step.Name == name {
			return step, true
		}
	}
	return Step{}, false
}

// DefaultIdleTimeout stops a step that has printed nothing for this long. An
// agent prints a line for every message and action, so only a hung one, or a
// single tool call this long, stays quiet for it.
const DefaultIdleTimeout = 15 * time.Minute

// RunRequest is everything a runner needs to start one run. It carries no
// secrets. The steps run in order in one empty workspace.
type RunRequest struct {
	RunID          string            `json:"run_id"`
	TicketID       string            `json:"ticket_id"`
	ParentTicketID string            `json:"parent_ticket_id,omitempty"`
	MergeSHA       string            `json:"merge_sha,omitempty"`
	Preset         string            `json:"preset"`
	Repository     string            `json:"repository"`
	Branch         string            `json:"branch"`
	BaseBranch     string            `json:"base_branch,omitempty"`
	Vars           map[string]string `json:"vars,omitempty"`
	Inputs         map[string]string `json:"inputs,omitempty"`
	Prompt         string            `json:"prompt"`
	// Files are the factory's prompts and scripts, by path such as
	// prompts/plan.md. They are written to the control directory.
	Files         map[string]string `json:"files,omitempty"`
	Steps         []Step            `json:"steps"`
	TimeoutMillis int64             `json:"timeout_millis"`
	GitName       string            `json:"git_name"`
	GitEmail      string            `json:"git_email"`
	// GitHubToken is a short-lived token for Repository alone: from a GitHub
	// App, or for Azure DevOps a personal access token or Entra ID access
	// token. Without it, a GitHub run uses the runner's GH_TOKEN. The JSON
	// name stays github_token so runners and control planes of different
	// versions still understand each other.
	GitHubToken string `json:"github_token,omitempty"`
	// RefreshToken, when set, asks the control plane for a new GitHubToken.
	// A local or Docker runner sets it, and each step starts with a fresh
	// token, so no step outlives the hour a token lasts. It is never sent.
	RefreshToken func(ctx context.Context) (string, error) `json:"-"`
	// MCPTokens are OAuth access tokens for the MCP servers the run's agents
	// sign in to, by server. Steps get them as protocol.MCPTokensEnv. Like
	// GitHubToken, they are never written to disk.
	MCPTokens map[string]string `json:"mcp_tokens,omitempty"`
	// RefreshMCPTokens, when set, asks the control plane for new MCPTokens. A
	// local or Docker runner sets it, so each step starts with fresh ones. It
	// is never sent.
	RefreshMCPTokens func(ctx context.Context) (map[string]string, error) `json:"-"`
	// PauseRequested, when set, says whether someone has paused the job.
	// The run asks it before each step after checkout, and when it says yes
	// stops there with a checkpoint. It is never sent.
	PauseRequested func() bool `json:"-"`
	// ResumeFromStep, when set, runs checkout (if present), restores
	// Checkpoint, skips earlier steps, and executes from this step onward.
	ResumeFromStep string `json:"resume_from_step,omitempty"`
	// Budget, when set, is what the run may spend on agents.
	Budget *Budget `json:"budget,omitempty"`
	// Keep lists control-directory paths, such as orch, that a checkpoint
	// saves and a resumed run puts back.
	Keep []string `json:"keep,omitempty"`
	// Image, when set, is the image the run's project asks for, which a
	// Docker runner runs the job in instead of its own. Other runners are
	// never given such a run, and refuse one.
	Image string `json:"image,omitempty"`
	// TeamLabel is the label of the team the job belongs to, when teams are
	// on: machinist file-issues puts it on every issue it files, so the
	// issues are the team's too.
	TeamLabel string `json:"team_label,omitempty"`
	// TeamLabels are every team's label, while teams are on: a plan's task
	// may name one in its "Team:" line, and machinist file-issues files it
	// for that team.
	TeamLabels []string             `json:"team_labels,omitempty"`
	Checkpoint *protocol.Checkpoint `json:"checkpoint,omitempty"`
}

// RunResult is what one run produced, on either runner type.
type RunResult struct {
	State  State
	Report *protocol.Report
	Error  string
	Stages []protocol.StageResult
	// Patch is the change a step saved in protocol.PatchFile, because it
	// could not push it.
	Patch []byte `json:",omitempty"`
	// Ship is what the merge step left in protocol.ShipFile, for the control
	// plane to see the pull request through its checks.
	Ship *protocol.Ship `json:",omitempty"`
	// FailedStep names the step that failed or timed out, when any.
	FailedStep string `json:"failed_step,omitempty"`
	// GateStep names the gate step that paused the run, when State is StateWaiting.
	GateStep string `json:"gate_step,omitempty"`
	// GateDetails holds the optional details file body read at a gate step.
	GateDetails string `json:"gate_details,omitempty"`
	// PausedStep names the step the run stopped before, when State is
	// StatePaused.
	PausedStep string `json:"paused_step,omitempty"`
	// Checkpoint holds workspace commits, uncommitted changes and control files
	// captured when a step after checkout fails or pauses at a gate.
	Checkpoint *protocol.Checkpoint `json:"checkpoint,omitempty"`
	// Triggers lists downstream presets recorded by trigger steps during the run.
	Triggers []protocol.TriggerRequest `json:"triggers,omitempty"`
}

// ValidRunID reports whether value has the form run_ and 24 hex characters.
func ValidRunID(value string) bool {
	if len(value) != len("run_")+24 || !strings.HasPrefix(value, "run_") {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "run_"))
	return err == nil
}

// ErrNoGitHubToken means a run has no token of its own and the runner has no
// GH_TOKEN to fall back on.
var ErrNoGitHubToken = errors.New("no GitHub token: give the control plane a GitHub App (github.app), or set GH_TOKEN on the runner")

// ErrNoAzureDevOpsToken means a run on Azure DevOps came without a token.
// The control plane gives every such run one; runners have no fallback.
var ErrNoAzureDevOpsToken = errors.New("no Azure DevOps token: configure azure_devops on the control plane")

// RunToken is the token a run's steps use: the run's own, or else fallback,
// the runner's GH_TOKEN, which only serves GitHub repositories.
func RunToken(request RunRequest, fallback string) (string, error) {
	if request.GitHubToken != "" {
		return request.GitHubToken, nil
	}
	if forge.ProviderOf(request.Repository) != forge.GitHub {
		return "", ErrNoAzureDevOpsToken
	}
	if fallback != "" {
		return fallback, nil
	}
	return "", ErrNoGitHubToken
}
