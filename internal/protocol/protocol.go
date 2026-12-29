package protocol

import (
	"regexp"
	"slices"
	"strings"
)

var validControlFileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// ValidControlFileName reports whether name is a safe single-segment filename
// inside $MACHINIST_DIR (no slashes, no leading dot, no path traversal).
func ValidControlFileName(name string) bool { return validControlFileName.MatchString(name) }

// StepsHarness is the one kind of run: a preset's steps. A runner that does not
// offer it is an older runner that cannot run steps.
const StepsHarness = "steps"

// PollRequest offers the harnesses this runner can run. Kind and Slots say
// where it runs and how many runs it does at once, for the fleet page.
type PollRequest struct {
	// Harnesses is "steps" and, when Probed, every agent harness the runner
	// found installed, such as "claude".
	Harnesses []string `json:"harnesses"`
	// Labels are optional host tags configured on this runner (e.g. macos, gpu).
	Labels []string `json:"labels,omitempty"`
	// Probed says the runner looked for its harnesses. The control plane then
	// gives it only jobs whose agents it can run. A runner that did not look,
	// such as a Kubernetes runner or one from before this, takes any job.
	Probed bool   `json:"probed,omitempty"`
	Kind   string `json:"kind,omitempty"`
	Slots  int    `json:"slots,omitempty"`
	// Features lists what this runner's steps support beyond the first
	// protocol, such as FeatureControlFlow. A runner from before lists none.
	Features []string `json:"features,omitempty"`
	// Images are the patterns of the images this runner lets a project run
	// its jobs in, from docker.allowed_images. A runner that lists none, as
	// every local and Kubernetes runner and every runner from before, gets
	// no job whose project names an image.
	Images []string `json:"images,omitempty"`
}

// Runner features a pipeline may need.
const (
	// FeatureControlFlow is a runner that honours a step's if and
	// continue_on_error, and gives steps MACHINIST_OUTPUT and MACHINIST_STOP.
	FeatureControlFlow = "control-flow"
	// FeatureTaskAndHide is a runner whose machinist agent takes --task-file,
	// and that hides a step's hide paths while it runs.
	FeatureTaskAndHide = "task-and-hide"
	// FeatureParallel is a runner that runs a group's branches side by side.
	FeatureParallel = "parallel"
	// FeatureLoops is a runner that runs loops and keeps a run's budget.
	FeatureLoops = "loops"
	// FeatureAgentAccess is a runner that takes a factory's mcp/ files and
	// gives agents only the tools and MCP servers their files list.
	FeatureAgentAccess = "agent-access"
	// FeatureStepPrompt is a runner that gives a step's prompt to the
	// agents it runs, as MACHINIST_STEP_PROMPT.
	FeatureStepPrompt = "step-prompt"
	// FeatureRules is a runner whose agents follow the shared prompts a
	// step names as its rules, as MACHINIST_RULES, and no others.
	FeatureRules = "rules"
	// FeatureKeep is a runner whose checkpoints save the control-directory
	// paths a pipeline keeps, and whose resumed runs put them back.
	FeatureKeep = "keep"
	// FeatureStepImages is a runner that runs a step in the step's own image.
	FeatureStepImages = "step-images"
	// FeatureServices is a runner that starts a step's services beside it.
	FeatureServices = "services"
	// FeatureMCPOAuth is a runner that takes a run's OAuth access tokens for
	// MCP servers and gives each to the agents that use its server.
	FeatureMCPOAuth = "mcp-oauth"
	// FeatureLoopGates is a runner that pauses at a gate among a loop's
	// steps, and resumes the loop at the step after it, the same time round.
	FeatureLoopGates = "loop-gates"
	// FeatureAsk is a runner that gives steps MACHINIST_ASK, and ends a run
	// whose step wrote a question there with OutcomeNeedsInput.
	FeatureAsk = "ask"
	// FeatureWaitOn is a runner that gives steps MACHINIST_WAIT_ON, and sends
	// the issues a question waits on with it, in Report.WaitsOn.
	FeatureWaitOn = "wait-on"
)

// Features is everything this version of the runner supports.
var Features = []string{FeatureControlFlow, FeatureTaskAndHide, FeatureParallel, FeatureLoops, FeatureAgentAccess, FeatureStepPrompt, FeatureRules, FeatureKeep, FeatureMCPOAuth, FeatureStepImages, FeatureServices, FeatureLoopGates, FeatureAsk, FeatureWaitOn}

// ContainerFeatures are the features only a runner that starts a container
// for each job has.
var ContainerFeatures = []string{FeatureStepImages, FeatureServices}

// MCPTokensEnv is the step variable that holds a run's OAuth access tokens
// for MCP servers, as a JSON object from server name to token. machinist
// agent reads it; nothing else should.
const MCPTokensEnv = "MACHINIST_MCP_TOKENS"

// MCPTokens is a run's fresh OAuth access tokens for MCP servers, by server.
// A runner asks for them by naming the servers it has tokens for.
type MCPTokens struct {
	Servers []string          `json:"servers,omitempty"`
	Tokens  map[string]string `json:"tokens,omitempty"`
}

// MCPDiscoveryPoll is a runner asking for an MCP server to list the tools
// of. Env names the environment variables its steps get, never their values,
// so it is given only servers whose secrets it has.
type MCPDiscoveryPoll struct {
	Env []string `json:"env"`
	// Stdio says the runner starts a stdio server where its agents would, so
	// it can list the tools of one.
	Stdio bool `json:"stdio"`
}

// MCPDiscovery is an MCP server to list the tools of, as its mcp/<name>.json
// holds it. An empty Server means there is none.
type MCPDiscovery struct {
	Server string `json:"server,omitempty"`
	Body   string `json:"body,omitempty"`
}

// MCPDiscoveryResult is what a runner found on a server: its tools, or why it
// could not list them. Body is the server it was given.
type MCPDiscoveryResult struct {
	Server string    `json:"server"`
	Body   string    `json:"body"`
	Tools  []MCPTool `json:"tools"`
	Error  string    `json:"error,omitempty"`
}

// MCPTool is one tool an MCP server offers, with what the server says of it.
type MCPTool struct {
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	// ReadOnly says the tool changes nothing; Destructive that it may
	// delete or overwrite. Both are the server's own hints.
	ReadOnly    bool `json:"read_only,omitempty"`
	Destructive bool `json:"destructive,omitempty"`
}

// HeartbeatResponse says what the runner should do with the run it holds.
type HeartbeatResponse struct {
	// Cancel says to stop the run now.
	Cancel bool `json:"cancel"`
	// Pause says someone paused the job: the run stops before its next
	// step and saves a checkpoint to resume from.
	Pause bool `json:"pause,omitempty"`
}

// Completion ends a run. Error says why a run has no report. Patch is the
// change a step saved when it could not push it, so it can be recovered
// without running the job again.
type Completion struct {
	State  string        `json:"state"`
	Report *Report       `json:"report,omitempty"`
	Tokens *int64        `json:"tokens,omitempty"`
	Cost   *float64      `json:"cost,omitempty"`
	Error  string        `json:"error,omitempty"`
	Stages []StageResult `json:"stages,omitempty"`
	Patch  []byte        `json:"patch,omitempty"`
	// Ship asks the control plane to see the job's pull request through its
	// checks, and to merge it when Ship allows. The runner is free once the
	// run ends, so no runner waits on CI.
	Ship *Ship `json:"ship,omitempty"`
	// FailedStep names the step that failed or timed out, when any.
	FailedStep string `json:"failed_step,omitempty"`
	// GateStep names the gate step that paused the run, when State is waiting.
	GateStep string `json:"gate_step,omitempty"`
	// GateDetails holds the optional details file body read at a gate step.
	GateDetails string `json:"gate_details,omitempty"`
	// PausedStep names the step the run stopped before, when State is
	// paused. The job resumes there.
	PausedStep string `json:"paused_step,omitempty"`
	// Checkpoint carries workspace commits, uncommitted changes and control
	// files saved when a step after checkout fails or pauses at a gate, so the
	// job can resume from a later step.
	Checkpoint *Checkpoint `json:"checkpoint,omitempty"`
	// Triggers lists downstream presets recorded by trigger steps during the run.
	Triggers []TriggerRequest `json:"triggers,omitempty"`
}

// TriggerRequest records a downstream preset triggered by a trigger step during
// a run. The control plane creates the linked child job when the run completes
// or pauses at a gate, so sandboxed runners never call the API mid-run.
type TriggerRequest struct {
	Step   string            `json:"step"`
	Preset string            `json:"preset"`
	Vars   map[string]string `json:"vars,omitempty"`
}

// CheckpointControlFiles lists the $MACHINIST_DIR control files persisted in a
// failure checkpoint and restored when retrying from a step.
var CheckpointControlFiles = []string{
	"review.json",
	"first-review.json",
	"assumptions.md",
	"merge-gate.json",
	StepsFile,
}

// ReservedKeepRoots are the control-directory names the runner writes itself,
// which a pipeline cannot keep: a resumed run gets them afresh.
var ReservedKeepRoots = []string{"agents", "prompts", "scripts", "mcp", "branches", "prompt.md", StepsFile}

// KeepPathReserved reports whether a kept path is, or is under, one of
// ReservedKeepRoots.
func KeepPathReserved(path string) bool {
	first, _, _ := strings.Cut(path, "/")
	return slices.Contains(ReservedKeepRoots, first)
}

// StepsFile is the control file where the runner keeps each step's outcome
// and outputs, so steps can read them and a resumed run still has them.
const StepsFile = "steps.json"

// Checkpoint is the workspace state saved when a step after checkout fails or
// pauses at a gate, bounded to MaxPatchBytes in total payload size.
type Checkpoint struct {
	FailedStep   string            `json:"failed_step"`
	HeadSHA      string            `json:"head_sha,omitempty"`
	BaseRef      string            `json:"base_ref,omitempty"`
	BaseSHA      string            `json:"base_sha,omitempty"`
	Patch        []byte            `json:"patch,omitempty"`
	Worktree     []byte            `json:"worktree,omitempty"`
	ControlFiles map[string]string `json:"control_files,omitempty"`
	// Kept is a gzipped tar of the regular files under the control-directory
	// paths the pipeline keeps, put back when the run resumes.
	Kept []byte `json:"kept,omitempty"`
}

// SizeBytes returns the total payload size of the checkpoint in bytes.
func (c *Checkpoint) SizeBytes() int {
	if c == nil {
		return 0
	}
	total := len(c.FailedStep) + len(c.HeadSHA) + len(c.BaseRef) + len(c.BaseSHA) + len(c.Patch) + len(c.Worktree) + len(c.Kept)
	for name, body := range c.ControlFiles {
		total += len(name) + len(body)
	}
	return total
}

// ShipFile is where machinist merge leaves the Ship for the control plane, in
// the control directory.
const ShipFile = "ship.json"

// Ship is what the merge step found, which decides whether the control plane
// may merge the pull request once its checks pass. The control plane also
// requires github.auto_merge, whatever a step says.
type Ship struct {
	// Verdict is the verdict in review.json, or empty when there was none.
	Verdict string `json:"verdict,omitempty"`
	// WithoutReview means the preset has no review step, so no verdict is
	// needed.
	WithoutReview bool `json:"without_review,omitempty"`
	// Hold says why the pull request must stay open, such as an invalid
	// review.json. Its checks are still watched, so a failed one fails the job.
	Hold string `json:"hold,omitempty"`
	// Head is the pull request's head commit when the step ran, after the
	// review. Only that commit, or one the control plane's own branch update
	// made from it, may merge.
	Head string `json:"head,omitempty"`
	// MergeGateDecision, MergeGateRisk and MergeGateReason carry the judgment
	// from merge-gate.json when the merge-gate step produced a valid verdict.
	MergeGateDecision string `json:"merge_gate_decision,omitempty"`
	MergeGateRisk     string `json:"merge_gate_risk,omitempty"`
	MergeGateReason   string `json:"merge_gate_reason,omitempty"`
}

const (
	// PatchFile is where a step leaves the job's change, in the control
	// directory, when it could not push it. machinist push writes it.
	PatchFile = "change.patch"
	// MaxPatchBytes caps a saved patch. A larger one is not kept.
	MaxPatchBytes = 4 << 20
	// MaxControlFileBytes caps a single control file read from $MACHINIST_DIR
	// (such as result.md or a gate's details file).
	MaxControlFileBytes = 64 << 10
)

// GitHubToken is a new token for a run's repository, for a runner whose run
// outlasts the one it started with.
type GitHubToken struct {
	Token string `json:"token"`
}

// StageSkipped is the state of a stage that never ran, because an earlier
// stage ended the run or was skipped when resuming from a checkpoint.
// StageWaiting is the state of a gate stage that paused the run for approval.
//
// A skipped stage's outcome says why it was skipped: resumed (before the step
// a run resumed from), condition_false (its if was false) or stopped (an
// earlier step wrote MACHINIST_STOP). A failed or timed-out stage whose
// outcome is continued had continue_on_error, so the run went on.
const (
	StageSkipped               = "skipped"
	StageWaiting               = "waiting"
	StageOutcomeResumed        = "resumed"
	StageOutcomeConditionFalse = "condition_false"
	StageOutcomeStopped        = "stopped"
	StageOutcomeContinued      = "continued"
)

// StageResult is what one stage of a run produced. State is a runner state or
// StageSkipped. Outcome is the report outcome of an agent stage.
type StageResult struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	State   string   `json:"state"`
	Outcome string   `json:"outcome,omitempty"`
	Tokens  *int64   `json:"tokens,omitempty"`
	Cost    *float64 `json:"cost,omitempty"`
	// CostUnknown is true when an agent in the step reports no cost, so Cost,
	// when set, is only part of what the step spent.
	CostUnknown    bool   `json:"cost_unknown,omitempty"`
	DurationMillis int64  `json:"duration_millis,omitempty"`
	Error          string `json:"error,omitempty"`
	// Agents are the factory agents the step ran, in order.
	Agents []Agent `json:"agents,omitempty"`
	// Outputs are what the step wrote to $MACHINIST_OUTPUT.
	Outputs map[string]string `json:"outputs,omitempty"`
	// Detail explains the outcome in a line, such as the condition that was
	// false or the step that stopped the run.
	Detail string `json:"detail,omitempty"`
	// Group names the parallel group a branch ran in. A group's own stage
	// has kind StageKindGroup and comes before its branches.
	Group string `json:"group,omitempty"`
	// Iteration is the time round a loop's step ran, from 1.
	Iteration int `json:"iteration,omitempty"`
}

// The kinds of stage that hold others: a group of parallel branches, and a
// loop, whose steps' stages follow it, once for each time round.
const (
	StageKindGroup = "group"
	StageKindLoop  = "loop"
)

// HoldReasonOutput is the output a step sets to keep the job's pull request
// open for a person, saying why.
const HoldReasonOutput = "hold_reason"

// HoldReason is why the steps of a finished run hold its pull request for a
// person, or empty when none does. A step that ran more than once counts as it
// last ran, and the last step that holds wins.
func HoldReason(stages []StageResult) string {
	seen := map[string]bool{}
	for _, stage := range slices.Backward(stages) {
		if seen[stage.Name] || stage.State == StageSkipped && len(stage.Outputs) == 0 {
			continue
		}
		seen[stage.Name] = true
		if reason := strings.TrimSpace(stage.Outputs[HoldReasonOutput]); reason != "" {
			return reason
		}
	}
	return ""
}

// Agent names one of the factory's agents and what runs it. Model is empty
// when the agent uses its harness's default.
type Agent struct {
	Name    string `json:"name"`
	Harness string `json:"harness"`
	Model   string `json:"model,omitempty"`
}

// Totals adds up the tokens and cost the stages reported. It returns nil for
// each that no stage reported.
func Totals(stages []StageResult) (*int64, *float64) {
	var tokens *int64
	var cost *float64
	for _, stage := range stages {
		if stage.Tokens != nil {
			if tokens == nil {
				tokens = new(int64)
			}
			*tokens += *stage.Tokens
		}
		if stage.Cost != nil {
			if cost == nil {
				cost = new(float64)
			}
			*cost += *stage.Cost
		}
	}
	return tokens, cost
}
