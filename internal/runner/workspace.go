package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/owainlewis/machinist/internal/flow"
	"github.com/owainlewis/machinist/internal/harness"
	"github.com/owainlewis/machinist/internal/protocol"
)

const (
	maxControlFile = protocol.MaxControlFileBytes
	defaultSummary = "Every step passed."
)

var (
	varName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	// FilePath is the form of a factory file a run carries.
	FilePath = regexp.MustCompile(`^(agents|mcp|prompts|scripts)/[A-Za-z0-9][A-Za-z0-9_.-]*$`)
)

const defaultPath = "/usr/local/bin:/usr/bin:/bin"

// WorkspaceOptions describes the private directory and credentials of one run.
type WorkspaceOptions struct {
	Request     RunRequest
	Root        string
	GitHubToken string
	// Environment is the base environment: the allowlist and the runner's env.
	Environment []string
	// Home is private to the run unless the runner shares the user's login.
	Home string
	// CacheDirectory outlives runs, so a step can keep what it would otherwise
	// fetch again each run, such as a copy of the repository. Steps see it as
	// MACHINIST_CACHE_DIR. Empty when the runner keeps nothing between runs.
	CacheDirectory string
	// Image is the image the job runs in, and Containers starts the others
	// its steps need. Both are empty outside a Docker run.
	Image      string
	Containers Containers
}

// Workspace is an empty directory, the control directory beside it and the
// complete environment of the steps. The control directory holds prompt.md and
// the factory's agents/, prompts/ and scripts/, and a step can leave result.md there. scripts/ is first on PATH, so a step runs a script by name. It is outside the
// workspace, so a clone into the workspace never commits it.
type Workspace struct {
	Directory   string
	Control     string
	Environment []string
	// Image is the image the job runs in; a step that names another runs
	// through Containers. See WorkspaceOptions.
	Image      string
	Containers Containers
}

// PrepareWorkspace makes an empty workspace and writes the prompt beside it.
// Nothing is cloned: checking out a repository is a step like any other.
func PrepareWorkspace(options WorkspaceOptions) (Workspace, error) {
	request := options.Request
	if err := os.MkdirAll(options.Home, 0o700); err != nil {
		return Workspace{}, err
	}
	var paths [2]string
	for index, name := range []string{"workspace", "control"} {
		directory := filepath.Join(options.Root, name)
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return Workspace{}, err
		}
		canonical, err := filepath.EvalSymlinks(directory)
		if err != nil {
			return Workspace{}, err
		}
		paths[index] = canonical
	}
	workspace := Workspace{Directory: paths[0], Control: paths[1], Image: options.Image, Containers: options.Containers}
	if err := os.WriteFile(filepath.Join(workspace.Control, "prompt.md"), []byte(request.Prompt), 0o600); err != nil {
		return Workspace{}, err
	}
	if err := writeFiles(workspace.Control, request.Files); err != nil {
		return Workspace{}, err
	}
	environment, err := stepEnvironment(options, workspace.Control)
	if err != nil {
		return Workspace{}, err
	}
	workspace.Environment = environment
	return workspace, nil
}

// writeFiles writes the factory's agents, MCP servers, prompts and scripts. Scripts are executable.
func writeFiles(control string, files map[string]string) error {
	for path, body := range files {
		if !FilePath.MatchString(path) || strings.Contains(path, "..") {
			return fmt.Errorf("invalid factory file %q", path)
		}
		mode := os.FileMode(0o600)
		if strings.HasPrefix(path, "scripts/") {
			mode = 0o700
		}
		target := filepath.Join(control, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(target, []byte(body), mode); err != nil {
			return err
		}
	}
	return nil
}

// withScriptsOnPath puts the factory's scripts first on PATH, and the running
// machinist's own directory last, so a step can call machinist agent-log even
// when machinist is not installed on PATH. When a key is listed twice, a
// process sees the last value.
func withScriptsOnPath(environment []string, control string) []string {
	path := defaultPath
	for _, entry := range environment {
		if value, ok := strings.CutPrefix(entry, "PATH="); ok && value != "" {
			path = value
		}
	}
	path = filepath.Join(control, "scripts") + string(os.PathListSeparator) + path
	if executable, err := os.Executable(); err == nil {
		path += string(os.PathListSeparator) + filepath.Dir(executable)
	}
	return append(environment, "PATH="+path)
}

func stepEnvironment(options WorkspaceOptions, control string) ([]string, error) {
	request := options.Request
	if err := protocol.ValidateBaseBranch(request.BaseBranch); err != nil {
		return nil, err
	}
	environment := append([]string(nil), options.Environment...)
	environment = append(environment,
		"HOME="+options.Home,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME="+request.GitName, "GIT_COMMITTER_NAME="+request.GitName,
		"GIT_AUTHOR_EMAIL="+request.GitEmail, "GIT_COMMITTER_EMAIL="+request.GitEmail,
		"MACHINIST_JOB_ID="+request.TicketID,
		"MACHINIST_PRESET="+request.Preset,
		"MACHINIST_BRANCH="+request.Branch,
		"MACHINIST_BASE_BRANCH="+request.BaseBranch,
		"MACHINIST_BASE_REF="+protocol.BaseRef(request.BaseBranch),
		"MACHINIST_DIR="+control,
	)
	if request.ParentTicketID != "" {
		environment = append(environment, "MACHINIST_PARENT_JOB_ID="+request.ParentTicketID)
	}
	if request.MergeSHA != "" {
		environment = append(environment, "MACHINIST_MERGE_SHA="+request.MergeSHA)
	}
	if request.TeamLabel != "" {
		environment = append(environment, "MACHINIST_TEAM_LABEL="+request.TeamLabel)
	}
	if len(request.TeamLabels) > 0 {
		environment = append(environment, "MACHINIST_TEAM_LABELS="+protocol.FormatPlanTeams(request.TeamLabels))
	}
	if options.CacheDirectory != "" {
		if err := os.MkdirAll(options.CacheDirectory, 0o700); err != nil {
			return nil, err
		}
		environment = append(environment, "MACHINIST_CACHE_DIR="+options.CacheDirectory)
	}
	environment = withScriptsOnPath(environment, control)
	for _, name := range slices.Sorted(maps.Keys(request.Vars)) {
		if !varName.MatchString(name) {
			return nil, fmt.Errorf("invalid var name %q", name)
		}
		environment = append(environment, "MACHINIST_"+strings.ToUpper(name)+"="+request.Vars[name])
	}
	for _, name := range slices.Sorted(maps.Keys(request.Inputs)) {
		if !varName.MatchString(name) || name == "repo" {
			return nil, fmt.Errorf("invalid input name %q", name)
		}
		value := request.Inputs[name]
		if strings.ContainsRune(value, '\x00') {
			return nil, fmt.Errorf("invalid input value for %q: contains NUL byte", name)
		}
		environment = append(environment, "MACHINIST_INPUT_"+strings.ToUpper(name)+"="+value)
	}
	if request.Repository != "" {
		host, err := hostEnvironment(options.GitHubToken, request.Repository)
		if err != nil {
			return nil, err
		}
		environment = append(environment, host...)
	}
	if len(request.MCPTokens) > 0 {
		entry, err := mcpTokensEntry(request.MCPTokens)
		if err != nil {
			return nil, err
		}
		environment = append(environment, entry)
	}
	return environment, nil
}

// mcpTokensEntry is the step variable that carries a run's MCP access tokens.
func mcpTokensEntry(tokens map[string]string) (string, error) {
	for server, token := range tokens {
		if token == "" || strings.ContainsAny(server+token, "\x00\r\n") {
			return "", fmt.Errorf("invalid MCP token for server %q", server)
		}
	}
	body, err := json.Marshal(tokens)
	if err != nil {
		return "", err
	}
	return protocol.MCPTokensEnv + "=" + string(body), nil
}

// RunSteps runs the steps of a request in order in a prepared workspace. Each
// step is a new process, and only the workspace carries over. The run ends at
// the first step that exits non-zero or times out. No step can wait for a
// person. The run timeout covers all steps together.
func RunSteps(ctx context.Context, request RunRequest, workspace Workspace, dataDirectory string) RunResult {
	if !ValidRunID(request.RunID) {
		return RunResult{State: StateFailed, Error: fmt.Sprintf("invalid run ID %q", request.RunID)}
	}
	if len(request.Steps) == 0 {
		return RunResult{State: StateFailed, Error: "the preset has no steps"}
	}
	runDirectory := filepath.Join(dataDirectory, "runs", request.RunID)
	if err := createDurableDirectory(runDirectory); err != nil {
		return RunResult{State: StateFailed, Error: fmt.Sprintf("create run directory: %v", err)}
	}
	// Every step appends to one event log, so the sequence numbers stay
	// continuous for the whole run.
	stageCount := len(request.Steps)
	for _, step := range request.Steps {
		stageCount += len(step.Parallel)
		if step.Loop != nil {
			stageCount += step.Loop.Max * len(step.Loop.Steps)
		}
	}
	log, err := newEventLogForSteps(filepath.Join(runDirectory, "events.jsonl"), stageCount)
	if err != nil {
		return RunResult{State: StateFailed, Error: err.Error()}
	}

	output := RunResult{State: StateSucceeded}
	// Each step has its stage, then, for a group, one for each branch, and,
	// for a loop, one for each of its steps each time round. A loop that
	// has not run shows its steps once.
	stages := make([][]protocol.StageResult, len(request.Steps))
	for index, step := range request.Steps {
		kind := "step"
		switch {
		case step.Gate != nil:
			kind = "gate"
		case step.Trigger != nil:
			kind = "trigger"
		case len(step.Parallel) > 0:
			kind = protocol.StageKindGroup
		case step.Loop != nil:
			kind = protocol.StageKindLoop
		}
		stages[index] = append(stages[index], protocol.StageResult{Name: step.Name, Kind: kind, State: protocol.StageSkipped})
		for _, inner := range step.Body() {
			stages[index] = append(stages[index], protocol.StageResult{Name: inner.Name, Kind: "step", State: protocol.StageSkipped, Group: step.Name})
		}
	}
	stagesOf := func(index int) []protocol.StageResult { return stages[index] }
	allStages := func() []protocol.StageResult { return slices.Concat(stages...) }
	// overBudget says why the run may not start another step: it has spent
	// its budget.
	overBudget := func() error {
		if request.Budget == nil {
			return nil
		}
		var tokens int64
		var cost float64
		for _, stage := range allStages() {
			if stage.Tokens != nil {
				tokens += *stage.Tokens
			}
			if stage.Cost != nil {
				cost += *stage.Cost
			}
		}
		if limit := request.Budget.Tokens; limit > 0 && tokens >= limit {
			return fmt.Errorf("the run has spent its budget of %d tokens (%d so far)", limit, tokens)
		}
		if limit := request.Budget.Cost; limit > 0 && cost >= limit {
			return fmt.Errorf("the run has spent its budget of $%.2f ($%.2f so far)", limit, cost)
		}
		return nil
	}
	resumeIdx := -1
	checkoutIdx := -1
	if request.ResumeFromStep != "" {
		// A gate among a loop's steps resumes the run at the loop, which
		// goes on from the step after the gate.
		resumeIdx = TopStep(request.Steps, request.ResumeFromStep)
		if resumeIdx < 0 {
			_ = log.close()
			return RunResult{State: StateFailed, Error: fmt.Sprintf("resume step %q is not in the preset", request.ResumeFromStep), Stages: allStages()}
		}
		checkoutIdx = stepIndex(request.Steps, "checkout")
	}
	restored := false
	// pauseRefused says the run could not save a checkpoint to pause with,
	// so it stops trying.
	pauseRefused := false
	steps := newStepFlow(workspace.Control, request.Inputs)
	// stoppedBy names the step that wrote MACHINIST_STOP or MACHINIST_ASK,
	// and stopReason is what it wrote. Every step after it is skipped. asked
	// says it was MACHINIST_ASK: the run waits for a person's answer, or for
	// the issues in waitsOn to be done.
	var stoppedBy, stopReason string
	var asked bool
	var waitsOn []int
	// fail ends the run at a step for a reason of the runner's own, not the
	// step's command.
	fail := func(index int, message string) {
		entry := &stages[index][0]
		entry.State = string(StateFailed)
		entry.Error = message
		output.State = StateFailed
		output.FailedStep = request.Steps[index].Name
		output.Error = fmt.Sprintf("step %s: %s", request.Steps[index].Name, message)
	}
	// skip marks a step that did not run, and its branches, with why.
	skip := func(index int, outcome, detail string) error {
		for position := range stagesOf(index) {
			entry := &stagesOf(index)[position]
			entry.Outcome, entry.Detail = outcome, detail
			if err := steps.record(entry.Name, flow.OutcomeSkipped, nil); err != nil {
				return err
			}
		}
		return nil
	}
	deadline := time.Now().Add(time.Duration(request.TimeoutMillis) * time.Millisecond)
	for index, step := range request.Steps {
		if resumeIdx >= 0 && index < resumeIdx && index != checkoutIdx {
			for position := range stagesOf(index) {
				stagesOf(index)[position].Outcome = protocol.StageOutcomeResumed
			}
			continue
		}
		if resumeIdx >= 0 && index == resumeIdx && !restored {
			if restoreErr := restoreCheckpoint(ctx, workspace, request.Checkpoint, log); restoreErr != nil {
				output.State = StateFailed
				output.FailedStep = step.Name
				output.Error = fmt.Sprintf("restore checkpoint: %v", restoreErr)
				break
			}
			restored = true
			if err := steps.load(); err != nil {
				fail(index, err.Error())
				break
			}
		}
		if stoppedBy != "" {
			_ = skip(index, protocol.StageOutcomeStopped, "Stopped by "+stoppedBy+".")
			continue
		}
		if !pauseRefused && request.PauseRequested != nil && canCheckpointStep(request.Steps, index) && request.PauseRequested() {
			// Someone paused the job: stop here with a checkpoint, and the
			// job resumes at this step. A workspace too large to save goes
			// on running instead, as if nobody had paused it.
			checkpoint, err := captureCheckpoint(workspace, request.Branch, request.BaseBranch, step.Name, request.Keep)
			if err == nil {
				_ = log.append("run.paused", "", "name="+step.Name)
				output.State = StatePaused
				output.PausedStep = step.Name
				output.Checkpoint = checkpoint
				break
			}
			pauseRefused = true
			_ = log.appendOutput("stderr", []byte(fmt.Sprintf("machinist: cannot pause before step %s: %v\n", step.Name, err)))
		}
		if allowed, err := steps.allows(step); err != nil {
			fail(index, err.Error())
			break
		} else if !allowed {
			_ = log.append("step.skipped", "", "name="+step.Name)
			if err := skip(index, protocol.StageOutcomeConditionFalse, "Skipped: "+step.If+" was false."); err != nil {
				fail(index, fmt.Sprintf("save %s: %v", protocol.StepsFile, err))
				break
			}
			continue
		}
		entry := &stages[index][0]
		if step.Gate != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				entry.State = string(StateCancelled)
				entry.Error = "run cancelled"
				output.State = StateCancelled
				output.FailedStep = step.Name
				output.Error = fmt.Sprintf("step %s: %s", step.Name, entry.Error)
				break
			}
			_ = log.append("step.started", "", "name="+step.Name)
			pause, message := pauseAtGate(request, workspace, step)
			if message != "" {
				fail(index, message)
				break
			}
			entry.State = protocol.StageWaiting
			output.State = StateWaiting
			output.GateStep, output.GateDetails, output.Checkpoint = pause.step, pause.details, pause.checkpoint
			break
		}
		if step.Trigger != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				entry.State = string(StateCancelled)
				entry.Error = "run cancelled"
				output.State = StateCancelled
				output.FailedStep = step.Name
				output.Error = fmt.Sprintf("step %s: %s", step.Name, entry.Error)
				break
			}
			_ = log.append("step.started", "", "name="+step.Name)
			intent := fmt.Sprintf("Trigger preset %s", step.Trigger.Preset)
			if len(step.Trigger.Vars) > 0 {
				parts := make([]string, 0, len(step.Trigger.Vars))
				for _, k := range slices.Sorted(maps.Keys(step.Trigger.Vars)) {
					parts = append(parts, fmt.Sprintf("%s=%s", k, step.Trigger.Vars[k]))
				}
				intent += " (" + strings.Join(parts, ", ") + ")"
			}
			_ = log.appendOutput("stdout", []byte(intent+"\n"))
			_ = log.append("step.trigger", "", intent)
			var vars map[string]string
			if len(step.Trigger.Vars) > 0 {
				vars = maps.Clone(step.Trigger.Vars)
			}
			output.Triggers = append(output.Triggers, protocol.TriggerRequest{
				Step:   step.Name,
				Preset: step.Trigger.Preset,
				Vars:   vars,
			})
			entry.State = string(StateSucceeded)
			if err := steps.record(step.Name, flow.OutcomeSuccess, nil); err != nil {
				fail(index, fmt.Sprintf("save %s: %v", protocol.StepsFile, err))
				break
			}
			continue
		}
		if err := overBudget(); err != nil {
			fail(index, err.Error())
			break
		}
		workspace.Environment = freshToken(ctx, request, workspace.Environment)
		beforeResult, _ := readControlFile(workspace.Control, "result.md")
		restoreHidden, hideErr := hidePaths(ctx, workspace, step.Hide)
		if hideErr != nil {
			fail(index, hideErr.Error())
			_ = steps.record(step.Name, flow.OutcomeFailure, nil)
			break
		}
		var done stepDone
		switch {
		case len(step.Parallel) > 0:
			done = runGroup(ctx, request, step, workspace, dataDirectory, log, deadline, steps, stagesOf(index))
		case step.Loop != nil:
			resumeAt := ""
			if index == resumeIdx && request.ResumeFromStep != step.Name {
				resumeAt = request.ResumeFromStep
			}
			done = runLoop(ctx, request, step, workspace, dataDirectory, log, deadline, steps, &stages[index], overBudget, resumeAt)
			// A loop adds its steps' stages as it goes.
			entry = &stages[index][0]
		default:
			done = runCommand(ctx, request, step, workspace, dataDirectory, log, deadline, workspace.Control, entry)
			done.by = step.Name
		}
		if done.gate != nil {
			// The loop waits at one of its gates: the run pauses there, and
			// the loop is not over. A loop hides nothing of its own.
			_ = restoreHidden()
			output.State = StateWaiting
			output.GateStep, output.GateDetails, output.Checkpoint = done.gate.step, done.gate.details, done.gate.checkpoint
			break
		}
		// The hidden paths come back whatever the step did. If they cannot,
		// the run ends here, even with continue_on_error, so no later step
		// runs on a working tree missing them.
		if restoreErr := restoreHidden(); restoreErr != nil {
			done.err = errors.Join(done.err, restoreErr)
			if done.state == StateSucceeded {
				done.state = StateFailed
			}
			done.continued, done.stop, done.ask, done.waitsOn = false, "", false, nil
			entry.State, entry.Outcome, entry.Detail = string(done.state), "", ""
			entry.Error = done.err.Error()
		}
		outcome := flow.OutcomeSuccess
		switch {
		case done.state != StateSucceeded || done.continued:
			outcome = flow.OutcomeFailure
		case done.skipped:
			outcome = flow.OutcomeSkipped
		}
		if recordErr := steps.record(step.Name, outcome, done.outputs); recordErr != nil && done.state == StateSucceeded {
			done.state, done.err = StateFailed, fmt.Errorf("save %s: %w", protocol.StepsFile, recordErr)
			entry.State, entry.Error = string(done.state), done.err.Error()
		}
		if done.continued {
			// A group's branches and a loop's steps each said so as they ended.
			if len(step.Body()) == 0 {
				_ = log.forStep(step.Name).append("step.continued", "", "name="+step.Name)
			}
			continue
		}
		if done.state != StateSucceeded {
			output.State = done.state
			output.FailedStep = step.Name
			output.Error = fmt.Sprintf("step %s: %s", step.Name, entry.Error)
			// Keep an explanation the failing step left in result.md.
			if done.state == StateFailed || done.state == StateTimedOut {
				if summary, readErr := readControlFile(workspace.Control, "result.md"); readErr == nil && summary != "" && summary != beforeResult {
					output.Report = &protocol.Report{Outcome: protocol.OutcomeFailed, Summary: summary, FailedStep: step.Name}
				}
				if canCheckpointStep(request.Steps, index) {
					if cp, cpErr := captureCheckpoint(workspace, request.Branch, request.BaseBranch, step.Name, request.Keep); cpErr == nil {
						output.Checkpoint = cp
					}
				}
			}
			break
		}
		if resumeIdx >= 0 && index == checkoutIdx && index < resumeIdx && !restored {
			if restoreErr := restoreCheckpoint(ctx, workspace, request.Checkpoint, log); restoreErr != nil {
				output.State = StateFailed
				output.FailedStep = request.Steps[resumeIdx].Name
				output.Error = fmt.Sprintf("restore checkpoint: %v", restoreErr)
				break
			}
			restored = true
			if err := steps.load(); err != nil {
				fail(resumeIdx, err.Error())
				break
			}
		}
		if done.stop != "" {
			stoppedBy, stopReason, asked, waitsOn = done.by, done.stop, done.ask, done.waitsOn
			_ = log.append("run.stopped", "", "name="+done.by)
		}
	}
	if output.State == StateCancelled && output.Checkpoint == nil {
		// A cancelled run keeps what it did, as a failed one does, so the job
		// can be retried from the step it stopped in rather than from scratch.
		if index := TopStep(request.Steps, output.FailedStep); canCheckpointStep(request.Steps, index) {
			if cp, cpErr := captureCheckpoint(workspace, request.Branch, request.BaseBranch, output.FailedStep, request.Keep); cpErr == nil {
				output.Checkpoint = cp
			}
		}
	}
	if output.State == StateSucceeded && output.Report == nil {
		output.Report, err = finalReport(workspace.Control)
		if err != nil {
			output.State, output.Error = StateFailed, err.Error()
		} else if stoppedBy != "" && output.Report.Summary == defaultSummary {
			// A run a step stopped early reports why, unless a step left
			// result.md to say more.
			output.Report.Summary = stopReason
		}
		if output.Report != nil && asked {
			// A question is what the person must answer, so it is the
			// summary even when a step left result.md.
			output.Report.Outcome, output.Report.Summary, output.Report.WaitsOn = protocol.OutcomeNeedsInput, stopReason, waitsOn
		}
	}
	if err := log.close(); err != nil && output.Error == "" {
		output.Error = err.Error()
	}
	output.Stages = allStages()
	output.Patch = savedPatch(workspace.Control)
	if output.State == StateSucceeded {
		output.Ship = handedOver(workspace.Control)
	}
	return output
}

// handedOver is the pull request a step handed to the control plane in
// protocol.ShipFile, or nil. A file that is not valid hands over nothing, so
// the pull request stays open for a person.
func handedOver(control string) *protocol.Ship {
	body, err := readControlFile(control, protocol.ShipFile)
	if err != nil || body == "" {
		return nil
	}
	var request protocol.Ship
	if json.Unmarshal([]byte(body), &request) != nil {
		return nil
	}
	return &request
}

// savedPatch is the change a step saved in the control directory because it
// could not push it, or nil. The workspace is removed after the run, so this is
// the only copy. A patch over protocol.MaxPatchBytes, or one that is not a
// regular file, is not kept.
func savedPatch(control string) []byte {
	path := filepath.Join(control, protocol.PatchFile)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > protocol.MaxPatchBytes {
		return nil
	}
	body, err := os.ReadFile(path)
	if err != nil || len(body) > protocol.MaxPatchBytes {
		return nil
	}
	return body
}

// stepUsage reads what the step's agent reported, which machinist agent
// leaves in the control directory: its tokens and cost, and the agent,
// harness and model that ran. It removes the file so the next step starts
// without it. A missing or unreadable file reports none.
func stepUsage(control string, entry *protocol.StageResult) {
	body, err := readControlFile(control, harness.UsageFile)
	_ = os.Remove(filepath.Join(control, harness.UsageFile))
	if err != nil || body == "" {
		return
	}
	var usage harness.Usage
	if json.Unmarshal([]byte(body), &usage) != nil {
		return
	}
	entry.Agents = usage.Agents
	if usage.Tokens < 0 || usage.Cost < 0 || (usage.Tokens == 0 && usage.Cost == 0) {
		return
	}
	entry.Tokens, entry.CostUnknown = &usage.Tokens, usage.CostUnknown
	// A harness that reports no cost leaves it unknown, not free.
	if usage.Cost > 0 || !usage.CostUnknown {
		entry.Cost = &usage.Cost
	}
}

// finalReport is the run's result: result.md, or a plain summary.
func finalReport(directory string) (*protocol.Report, error) {
	summary, err := readControlFile(directory, "result.md")
	if err != nil {
		return nil, err
	}
	if summary == "" {
		summary = defaultSummary
	}
	return &protocol.Report{Outcome: protocol.OutcomeNoChange, Summary: summary}, nil
}

// readControlFile reads a file a step left for Machinist. A missing file is empty.
func readControlFile(directory, name string) (string, error) {
	path := filepath.Join(directory, name)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", name)
	}
	if info.Size() > maxControlFile {
		return "", fmt.Errorf("%s is larger than %d bytes", name, maxControlFile)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(body)), nil
}

// runStep starts one step with sh -c and waits for it. The step gets the
// prompt on stdin too, so a command such as claude -p can read it there.
// freshToken swaps a new GitHub token into the step environment, when the
// run's token came from the control plane and it can make another. If it
// cannot, the step keeps the token it had, which may still be valid.
func freshToken(ctx context.Context, request RunRequest, environment []string) []string {
	environment = freshMCPTokens(ctx, request, environment)
	if request.GitHubToken == "" || request.RefreshToken == nil {
		return environment
	}
	token, err := request.RefreshToken(ctx)
	if err != nil || token == "" || strings.ContainsAny(token, "\r\n\x00") {
		return environment
	}
	fresh := make([]string, len(environment))
	for index, entry := range environment {
		switch {
		case strings.HasPrefix(entry, "GH_TOKEN="):
			entry = "GH_TOKEN=" + token
		case strings.HasPrefix(entry, "GITHUB_TOKEN="):
			entry = "GITHUB_TOKEN=" + token
		}
		fresh[index] = entry
	}
	return fresh
}

// freshMCPTokens swaps new MCP access tokens into the step environment, when
// the run has some and the control plane can make more. A server it gives no
// new token for keeps the one it had, which may still be valid.
func freshMCPTokens(ctx context.Context, request RunRequest, environment []string) []string {
	if len(request.MCPTokens) == 0 || request.RefreshMCPTokens == nil {
		return environment
	}
	fresh, err := request.RefreshMCPTokens(ctx)
	if err != nil || len(fresh) == 0 {
		return environment
	}
	tokens := maps.Clone(request.MCPTokens)
	for server, token := range fresh {
		if _, ok := tokens[server]; ok && token != "" {
			tokens[server] = token
		}
	}
	entry, err := mcpTokensEntry(tokens)
	if err != nil {
		return environment
	}
	updated := make([]string, 0, len(environment))
	for _, existing := range environment {
		if !strings.HasPrefix(existing, protocol.MCPTokensEnv+"=") {
			updated = append(updated, existing)
		}
	}
	return append(updated, entry)
}

// stepOverrideEnvironment builds a step's environment from the workspace base,
// replacing any inherited MACHINIST_HARNESS, MACHINIST_MODEL,
// MACHINIST_STEP_PROMPT or MACHINIST_RULES with the step's own (or omitting
// them when unset). MACHINIST_RULES is the step's rules, comma-separated.
func stepOverrideEnvironment(base []string, step Step) []string {
	env := make([]string, 0, len(base)+4)
	for _, entry := range base {
		if strings.HasPrefix(entry, "MACHINIST_HARNESS=") || strings.HasPrefix(entry, "MACHINIST_MODEL=") || strings.HasPrefix(entry, "MACHINIST_STEP_PROMPT=") || strings.HasPrefix(entry, "MACHINIST_RULES=") {
			continue
		}
		env = append(env, entry)
	}
	if step.Harness != "" {
		env = append(env, "MACHINIST_HARNESS="+step.Harness)
	}
	if step.Model != "" {
		env = append(env, "MACHINIST_MODEL="+step.Model)
	}
	if step.Prompt != "" {
		env = append(env, "MACHINIST_STEP_PROMPT="+step.Prompt)
	}
	if len(step.Rules) > 0 {
		env = append(env, "MACHINIST_RULES="+strings.Join(step.Rules, ","))
	}
	return env
}

// stepDone is how a command step or a group ended.
type stepDone struct {
	state State
	err   error
	// continued is a failure continue_on_error lets the run go on after.
	continued bool
	// outputs are what a command step wrote to MACHINIST_OUTPUT.
	outputs map[string]string
	// stop is what a step that succeeded wrote to MACHINIST_STOP or
	// MACHINIST_ASK, and by is the step that wrote it: the step itself, or a
	// group's branch. ask says it was MACHINIST_ASK, a question for a person.
	stop, by string
	ask      bool
	// waitsOn are the issues the question waits on, from MACHINIST_WAIT_ON.
	waitsOn []int
	// skipped is a group none of whose branches ran.
	skipped bool
	// gate is where a loop paused the run, at one of its gates.
	gate *gatePause
}

// gatePause is a run paused at a gate: the gate, what its details file
// says, and the workspace saved to resume from.
type gatePause struct {
	step       string
	details    string
	checkpoint *protocol.Checkpoint
}

// pauseAtGate reads the gate's details and saves the workspace, so the run
// can stop at the gate and resume after it. message says why it cannot.
func pauseAtGate(request RunRequest, workspace Workspace, step Step) (gatePause, string) {
	pause := gatePause{step: step.Name}
	var extraFiles []string
	if step.Gate.Details != "" {
		if !protocol.ValidControlFileName(step.Gate.Details) {
			return pause, fmt.Sprintf("invalid gate details filename %q", step.Gate.Details)
		}
		details, err := readControlFile(workspace.Control, step.Gate.Details)
		if err != nil {
			return pause, fmt.Sprintf("read gate details %s: %v", step.Gate.Details, err)
		}
		pause.details = details
		extraFiles = append(extraFiles, step.Gate.Details)
	}
	checkpoint, err := captureCheckpoint(workspace, request.Branch, request.BaseBranch, step.Name, request.Keep, extraFiles...)
	if err != nil {
		if errors.Is(err, errCheckpointTooLarge) {
			return pause, fmt.Sprintf("cannot pause at gate %s: workspace checkpoint exceeds the %d MiB limit (%v)", step.Name, protocol.MaxPatchBytes>>20, err)
		}
		return pause, fmt.Sprintf("cannot pause at gate %s: capture workspace checkpoint: %v", step.Name, err)
	}
	pause.checkpoint = checkpoint
	return pause, ""
}

// runCommand runs one command step with its MACHINIST_OUTPUT, MACHINIST_STOP
// and usage file in dir, and fills in its stage.
func runCommand(ctx context.Context, request RunRequest, step Step, workspace Workspace, dataDirectory string, log *eventLog, deadline time.Time, dir string, entry *protocol.StageResult) stepDone {
	if err := clearStepFiles(dir); err != nil {
		entry.State, entry.Error = string(StateFailed), err.Error()
		return stepDone{state: StateFailed, err: err}
	}
	stderr := &lastLine{}
	servicesCtx, cancelServices := context.WithDeadline(ctx, deadline)
	stopServices, err := startServices(servicesCtx, step, workspace)
	cancelServices()
	if err != nil {
		state := StateFailed
		if ctx.Err() != nil {
			state = StateCancelled
		}
		entry.State, entry.Error = string(state), err.Error()
		return stepDone{state: state, err: err}
	}
	result, err := runStep(ctx, request, step, workspace, dataDirectory, log, time.Until(deadline), dir, stderr)
	stopServices()
	done := stepDone{state: result.State, err: err}
	if done.state == "" {
		done.state = StateFailed
	}
	entry.DurationMillis = result.DurationMillis
	stepUsage(dir, entry)
	// Outputs are kept even from a failed step, so a step that goes on after
	// failing can say why. A malformed file fails the step.
	outputs, outputErr := stepOutputs(dir)
	done.outputs, entry.Outputs = outputs, outputs
	if outputErr != nil && done.state == StateSucceeded {
		done.state, done.err = StateFailed, outputErr
	}
	if done.state == StateSucceeded {
		reason, stopErr := stepStop(dir)
		if stopErr != nil {
			done.state, done.err = StateFailed, fmt.Errorf("read MACHINIST_STOP: %w", stopErr)
		}
		done.stop = reason
		// A question for a person stops the run too, and says more than a
		// stop reason the same step wrote.
		question, askErr := stepAsk(dir)
		if askErr != nil {
			done.state, done.err = StateFailed, fmt.Errorf("read MACHINIST_ASK: %w", askErr)
		}
		if question != "" {
			done.stop, done.ask = question, true
			waitsOn, waitErr := stepWaitOn(dir)
			if waitErr != nil {
				done.state, done.err = StateFailed, fmt.Errorf("read MACHINIST_WAIT_ON: %w", waitErr)
			}
			done.waitsOn = waitsOn
		}
	}
	entry.State = string(done.state)
	if done.state == StateSucceeded {
		return done
	}
	if done.err != nil {
		entry.Error = done.err.Error()
	}
	// A failed step's own last word on stderr is usually why it failed.
	if said := stderr.String(); said != "" && done.state == StateFailed {
		entry.Error = strings.TrimPrefix(entry.Error+": "+said, ": ")
	}
	// continue_on_error lets the run go on after a failure or a timeout, but
	// never after the run was cancelled.
	if step.ContinueOnError && done.state != StateCancelled && ctx.Err() == nil {
		done.continued = true
		entry.Outcome = protocol.StageOutcomeContinued
		entry.Detail = "Failed, and continue_on_error let the run go on."
	}
	return done
}

// branchesDirectory holds each branch's MACHINIST_OUTPUT, MACHINIST_STOP and
// usage file, so branches running side by side keep their own.
const branchesDirectory = "branches"

// runGroup runs a group's branches side by side and fills in their stages:
// stages[0] is the group's, then one per branch. Each branch's condition is
// read against the steps before the group. A branch that fails without
// continue_on_error cancels the others, and the group fails with it.
func runGroup(ctx context.Context, request RunRequest, group Step, workspace Workspace, dataDirectory string, log *eventLog, deadline time.Time, steps *stepFlow, stages []protocol.StageResult) stepDone {
	entry := &stages[0]
	started := time.Now()
	_ = log.forStep(group.Name).append("step.started", "", "name="+group.Name)
	branchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	allowed := make([]bool, len(group.Parallel))
	for index, branch := range group.Parallel {
		ok, err := steps.allows(branch)
		if err != nil {
			entry.State, entry.Error = string(StateFailed), branch.Name+": "+err.Error()
			return stepDone{state: StateFailed, err: errors.New(entry.Error)}
		}
		allowed[index] = ok
	}
	done := make([]stepDone, len(group.Parallel))
	var mu sync.Mutex
	firstFailed := ""
	var wait sync.WaitGroup
	for index, branch := range group.Parallel {
		if !allowed[index] {
			continue
		}
		dir := filepath.Join(workspace.Control, branchesDirectory, branch.Name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			stages[index+1].State, stages[index+1].Error = string(StateFailed), err.Error()
			done[index] = stepDone{state: StateFailed, err: err}
			mu.Lock()
			if firstFailed == "" {
				firstFailed = branch.Name
			}
			mu.Unlock()
			cancel()
			break
		}
		wait.Add(1)
		go func() {
			defer wait.Done()
			result := runCommand(branchCtx, request, branch, workspace, dataDirectory, log.forBranch(group.Name, branch.Name), deadline, dir, &stages[index+1])
			done[index] = result
			if result.state != StateSucceeded && !result.continued {
				mu.Lock()
				if firstFailed == "" {
					firstFailed = branch.Name
					cancel()
				}
				mu.Unlock()
			}
		}()
	}
	wait.Wait()
	entry.DurationMillis = time.Since(started).Milliseconds()

	groupDone := stepDone{state: StateSucceeded, skipped: true}
	failedBranch := -1
	for index, branch := range group.Parallel {
		stage := &stages[index+1]
		outcome := flow.OutcomeSkipped
		switch {
		case !allowed[index]:
			stage.Outcome = protocol.StageOutcomeConditionFalse
			stage.Detail = "Skipped: " + branch.If + " was false."
			_ = log.forBranch(group.Name, branch.Name).append("step.skipped", "", "name="+branch.Name)
		case done[index].state == "":
			// Never started, because a branch before it could not.
		case done[index].state == StateSucceeded:
			groupDone.skipped = false
			outcome = flow.OutcomeSuccess
			if done[index].stop != "" && groupDone.stop == "" {
				groupDone.stop, groupDone.by, groupDone.ask, groupDone.waitsOn = done[index].stop, branch.Name, done[index].ask, done[index].waitsOn
			}
		default:
			outcome = flow.OutcomeFailure
			groupDone.skipped = false
			if done[index].continued {
				groupDone.continued = true
				_ = log.forBranch(group.Name, branch.Name).append("step.continued", "", "name="+branch.Name)
			} else if branch.Name == firstFailed {
				failedBranch = index
			} else if done[index].state == StateCancelled && ctx.Err() == nil {
				stage.Detail = "Stopped because " + firstFailed + " failed."
			}
		}
		if err := steps.record(branch.Name, outcome, done[index].outputs); err != nil && failedBranch < 0 {
			failedBranch = index
			done[index] = stepDone{state: StateFailed, err: fmt.Errorf("save %s: %w", protocol.StepsFile, err)}
			stage.State, stage.Error = string(StateFailed), done[index].err.Error()
		}
	}
	switch {
	case failedBranch >= 0:
		branch := group.Parallel[failedBranch]
		groupDone = stepDone{state: done[failedBranch].state, err: done[failedBranch].err}
		if errors.Is(ctx.Err(), context.Canceled) {
			groupDone.state = StateCancelled
		}
		entry.State = string(groupDone.state)
		entry.Error = branch.Name + ": " + stages[failedBranch+1].Error
	case groupDone.continued:
		entry.State = string(StateFailed)
		entry.Outcome = protocol.StageOutcomeContinued
		entry.Detail = "A branch failed, and continue_on_error let the run go on."
	default:
		entry.State = string(StateSucceeded)
	}
	return groupDone
}

// runLoop runs a loop's steps in turn, then reads its until, and goes round
// again while it is false and fewer than Max times have run. Each time round
// adds a stage for each of its steps to stages, after the loop's own. A step
// that fails without continue_on_error fails the loop, and one that stops
// the run ends it. overBudget is checked before each step starts.
//
// A gate among the loop's steps pauses the run: the loop returns where it
// waits. resumeAt, when set, is the step after a gate a person approved, and
// the loop goes on from it, the same time round as it paused.
func runLoop(ctx context.Context, request RunRequest, loop Step, workspace Workspace, dataDirectory string, log *eventLog, deadline time.Time, steps *stepFlow, stages *[]protocol.StageResult, overBudget func() error, resumeAt string) stepDone {
	started := time.Now()
	_ = log.forStep(loop.Name).append("step.started", "", "name="+loop.Name)
	// The loop's steps show each time they run, not once beforehand.
	*stages = (*stages)[:1]
	finish := func(done stepDone, state State, message string) stepDone {
		entry := &(*stages)[0]
		entry.DurationMillis = time.Since(started).Milliseconds()
		entry.State = string(state)
		if state == StateSucceeded {
			entry.Detail = message
		} else {
			entry.Error = message
		}
		done.state = state
		if done.err == nil && state != StateSucceeded {
			done.err = errors.New(message)
		}
		return done
	}
	until, err := flow.Parse(loop.Loop.Until)
	if err != nil {
		return finish(stepDone{}, StateFailed, fmt.Sprintf("until %q: %v", loop.Loop.Until, err))
	}
	iteration := 0
	outputs := func() map[string]string { return map[string]string{"iteration": strconv.Itoa(iteration)} }
	if resumeAt != "" {
		// The time round the loop paused in, which steps.json kept.
		iteration, err = strconv.Atoi(steps.state.Steps[loop.Name].Outputs["iteration"])
		if err != nil || iteration < 1 || iteration > loop.Loop.Max {
			return finish(stepDone{}, StateFailed, fmt.Sprintf("resume at %s: the saved checkpoint does not say which time round the loop paused in", resumeAt))
		}
		iteration--
	}
	for iteration < loop.Loop.Max {
		iteration++
		if resumeAt == "" {
			// Conditions in the loop read how many times it has started.
			if err := steps.record(loop.Name, "", outputs()); err != nil {
				return finish(stepDone{outputs: outputs()}, StateFailed, fmt.Sprintf("save %s: %v", protocol.StepsFile, err))
			}
		}
		environment := append(slices.Clone(workspace.Environment), "MACHINIST_ITERATION="+strconv.Itoa(iteration))
		for _, step := range loop.Loop.Steps {
			kind := "step"
			if step.Gate != nil {
				kind = "gate"
			}
			*stages = append(*stages, protocol.StageResult{Name: step.Name, Kind: kind, State: protocol.StageSkipped, Group: loop.Name, Iteration: iteration})
			position := len(*stages) - 1
			if resumeAt != "" {
				// This time round ran up to a gate in an earlier run.
				if step.Name != resumeAt {
					(*stages)[position].Outcome = protocol.StageOutcomeResumed
					continue
				}
				resumeAt = ""
			}
			stage := func() *protocol.StageResult { return &(*stages)[position] }
			// failed ends the loop at this step, naming the time round.
			failed := func(done stepDone, message string) stepDone {
				done.outputs = outputs()
				return finish(done, done.state, fmt.Sprintf("%s (time %d): %s", step.Name, iteration, message))
			}
			view := log.forIteration(loop.Name, step.Name, iteration)
			if err := overBudget(); err != nil {
				stage().State, stage().Error = string(StateFailed), err.Error()
				return failed(stepDone{state: StateFailed, err: err}, err.Error())
			}
			allowed, err := steps.allows(step)
			if err != nil {
				stage().State, stage().Error = string(StateFailed), err.Error()
				return failed(stepDone{state: StateFailed, err: err}, err.Error())
			}
			if !allowed {
				stage().Outcome = protocol.StageOutcomeConditionFalse
				stage().Detail = "Skipped: " + step.If + " was false."
				_ = view.append("step.skipped", "", "name="+step.Name)
				_ = steps.record(step.Name, flow.OutcomeSkipped, nil)
				continue
			}
			if step.Gate != nil {
				if ctx.Err() != nil {
					stage().State, stage().Error = string(StateCancelled), "run cancelled"
					return failed(stepDone{state: StateCancelled, err: ctx.Err()}, "run cancelled")
				}
				_ = view.append("step.started", "", "name="+step.Name)
				pause, message := pauseAtGate(request, workspace, step)
				if message != "" {
					stage().State, stage().Error = string(StateFailed), message
					return failed(stepDone{state: StateFailed, err: errors.New(message)}, message)
				}
				stage().State = protocol.StageWaiting
				entry := &(*stages)[0]
				entry.DurationMillis = time.Since(started).Milliseconds()
				entry.State = protocol.StageWaiting
				entry.Detail = fmt.Sprintf("Waiting at %s the %s time round.", step.Name, ordinal(iteration))
				return stepDone{state: StateWaiting, outputs: outputs(), gate: &pause}
			}
			restoreHidden, hideErr := hidePaths(ctx, workspace, step.Hide)
			if hideErr != nil {
				stage().State, stage().Error = string(StateFailed), hideErr.Error()
				_ = steps.record(step.Name, flow.OutcomeFailure, nil)
				return failed(stepDone{state: StateFailed, err: hideErr}, hideErr.Error())
			}
			round := workspace
			round.Environment = environment
			done := runCommand(ctx, request, step, round, dataDirectory, view, deadline, workspace.Control, stage())
			if restoreErr := restoreHidden(); restoreErr != nil {
				done.err = errors.Join(done.err, restoreErr)
				done.state, done.continued, done.stop, done.ask, done.waitsOn = StateFailed, false, "", false, nil
				stage().State, stage().Outcome, stage().Detail, stage().Error = string(StateFailed), "", "", done.err.Error()
			}
			outcome := flow.OutcomeSuccess
			if done.state != StateSucceeded {
				outcome = flow.OutcomeFailure
			}
			if err := steps.record(step.Name, outcome, done.outputs); err != nil && done.state == StateSucceeded {
				done.state, done.err = StateFailed, fmt.Errorf("save %s: %w", protocol.StepsFile, err)
				stage().State, stage().Error = string(StateFailed), done.err.Error()
			}
			if done.continued {
				_ = view.append("step.continued", "", "name="+step.Name)
				continue
			}
			if done.state != StateSucceeded {
				return failed(stepDone{state: done.state, err: done.err}, stage().Error)
			}
			if done.stop != "" {
				// The run ends here, so the loop does too, having done its work.
				return finish(stepDone{outputs: outputs(), stop: done.stop, by: step.Name, ask: done.ask, waitsOn: done.waitsOn}, StateSucceeded, fmt.Sprintf("Stopped by %s the %s time round.", step.Name, ordinal(iteration)))
			}
		}
		if until.Eval(steps.state) {
			return finish(stepDone{outputs: outputs()}, StateSucceeded, fmt.Sprintf("Done after %d %s: %s held.", iteration, plural(iteration, "time", "times"), loop.Loop.Until))
		}
	}
	message := fmt.Sprintf("Ran %d %s, and %s never held.", iteration, plural(iteration, "time", "times"), loop.Loop.Until)
	if loop.ContinueOnError && ctx.Err() == nil {
		done := finish(stepDone{outputs: outputs(), continued: true}, StateFailed, message)
		entry := &(*stages)[0]
		entry.Outcome, entry.Detail = protocol.StageOutcomeContinued, message+" continue_on_error let the run go on."
		_ = log.forStep(loop.Name).append("step.continued", "", "name="+loop.Name)
		return done
	}
	return finish(stepDone{outputs: outputs()}, StateFailed, message)
}

func plural(count int, one, many string) string {
	if count == 1 {
		return one
	}
	return many
}

// ordinal spells a small count as first, second, and so on.
func ordinal(count int) string {
	words := []string{"first", "second", "third", "fourth", "fifth", "sixth", "seventh", "eighth", "ninth", "tenth"}
	if count >= 1 && count <= len(words) {
		return words[count-1]
	}
	return strconv.Itoa(count) + "th"
}

func runStep(ctx context.Context, request RunRequest, step Step, workspace Workspace, dataDirectory string, log *eventLog, remaining time.Duration, dir string, stderr io.Writer) (Result, error) {
	log = log.forStep(step.Name)
	if remaining <= 0 {
		return Result{State: StateTimedOut}, errors.New("the run timed out before this step started")
	}
	timeout := remaining
	if step.TimeoutMillis > 0 {
		timeout = min(timeout, time.Duration(step.TimeoutMillis)*time.Millisecond)
	}
	idle := DefaultIdleTimeout
	if step.IdleTimeoutMillis > 0 {
		idle = time.Duration(step.IdleTimeoutMillis) * time.Millisecond
	}
	if idle >= timeout {
		idle = 0
	}
	if err := log.append("step.started", "", "name="+step.Name); err != nil {
		return Result{}, err
	}
	environment := append(stepOverrideEnvironment(workspace.Environment, step),
		"MACHINIST_OUTPUT="+filepath.Join(dir, stepOutputFile),
		"MACHINIST_STOP="+filepath.Join(dir, stepStopFile),
		"MACHINIST_ASK="+filepath.Join(dir, stepAskFile),
		"MACHINIST_WAIT_ON="+filepath.Join(dir, stepWaitOnFile),
		"MACHINIST_USAGE="+filepath.Join(dir, harness.UsageFile),
	)
	args, err := stepArgs(step, workspace)
	if err != nil {
		return Result{State: StateFailed}, err
	}
	return Execute(ctx, Options{
		Environment:   environment,
		Prompt:        request.Prompt,
		RunID:         request.RunID,
		Command:       Command{Name: step.Name, Args: args, Timeout: timeout, IdleTimeout: idle},
		Directory:     workspace.Directory,
		DataDirectory: dataDirectory,
		Stdout:        io.Discard,
		Stderr:        stderr,
		log:           log,
	})
}

const (
	// lastLineKept is how much of a step's stderr is kept to find its last line.
	lastLineKept = 4096
	// lastLineShown caps the last line a failed step's error carries.
	lastLineShown = 300
)

// lastLine keeps the end of what a step writes, so a failed step's error can
// carry the last line it wrote.
type lastLine struct {
	mu   sync.Mutex
	tail []byte
}

func (l *lastLine) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.tail = append(l.tail, p...)
	if extra := len(l.tail) - lastLineKept; extra > 0 {
		l.tail = append(l.tail[:0], l.tail[extra:]...)
	}
	return len(p), nil
}

// String is the last line that is not blank, or "" when there is none. A long
// line keeps its end, where a message usually says what went wrong.
func (l *lastLine) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	text := strings.TrimRight(string(l.tail), " \t\r\n")
	if index := strings.LastIndexByte(text, '\n'); index >= 0 {
		text = text[index+1:]
	}
	text = strings.TrimSpace(text)
	if len(text) > lastLineShown {
		text = "…" + strings.ToValidUTF8(text[len(text)-lastLineShown:], "")
	}
	return text
}
