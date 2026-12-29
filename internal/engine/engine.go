// Package engine moves tickets through their states and hands runs to runners.
package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/forge"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
	"github.com/owainlewis/machinist/internal/ship"
	"github.com/owainlewis/machinist/internal/tickets"
)

const tickInterval = time.Second

// maxAttempts caps the runs of one job. A run only repeats when its runner was
// lost, so a runner that keeps dying cannot retry a job forever.
const maxAttempts = 3

// ErrInvalidCompletion means a runner sent a state Machinist does not know.
var ErrInvalidCompletion = errors.New("invalid run completion")

// ErrPermanentTrigger marks a trigger delivery error that cannot succeed on
// retry (such as an invalid or deleted preset), so the outbox drops it after
// logging instead of retrying indefinitely.
var ErrPermanentTrigger = errors.New("permanent trigger failure")

// PR is a pull request found for a ticket's branch.
type PR = forge.PR

// BotEmail is the commit author email of every agent run.
func BotEmail(handle string) string { return handle + "@users.noreply.github.com" }

// PRFinder finds the pull request for a branch, or nil if there is none.
type PRFinder func(ctx context.Context, repository, branch string) (*PR, error)

// PullRequests returns what watching one pull request needs of its host.
type PullRequests func(repository string, number int) ship.PullRequestHost

// ReviewReader returns the reviews people submitted on a pull request up to
// until (when non-zero), leaving out bots' and post-merge reviews.
type ReviewReader func(ctx context.Context, repository string, number int, until time.Time) (tickets.Reviews, error)

// TokenMinter returns a short-lived GitHub token for one repository, from the
// GitHub App of the job's owner (empty for no one). It returns ErrNoGitHubApp
// when no app serves that owner, and the runner then uses its own GH_TOKEN.
type TokenMinter func(ctx context.Context, owner, repository string) (string, error)

// IdentityFinder returns the name and email that a job's runs commit as, for
// a job owned by owner on repository. It returns ErrNoGitHubApp when nothing
// names one, such as no GitHub App serving the job's owner, and runs then
// commit as Handle.
type IdentityFinder func(ctx context.Context, owner, repository string) (name, email string, err error)

// MCPTokenSource returns an OAuth access token for each of servers, for a job
// owned by owner, which is empty for a job nobody owns: the owner's own
// account on a server, or else the one shared with everyone, unless the
// server takes only people's own. It refreshes a token about to expire. An
// error says which server has no account to use and how to connect one.
type MCPTokenSource func(ctx context.Context, owner string, servers []string) (map[string]string, error)

// TriggerRequest describes a linked child job created from a parent run's
// trigger step (or on_merge rule).
type TriggerRequest struct {
	Key            string
	Preset         string
	Repo           string
	Prompt         string
	Vars           map[string]string
	ParentTicketID string
	MergeSHA       string
	SourceURL      string
	By             string
}

// TriggerStarter creates a linked child job idempotently via Intake.
type TriggerStarter func(ctx context.Context, request TriggerRequest) (tickets.Ticket, bool, error)

type Options struct {
	Store      *tickets.Store
	Factory    *factory.Factory
	RunTimeout time.Duration
	Handle     string
	// AutoMerge reaches every step as MACHINIST_AUTO_MERGE, true or false.
	// A pull request merges only when it is true, whatever a step says.
	AutoMerge bool
	// StewardRetries is how many times PR Steward automatically requeues a job
	// on the same branch when its pull request fails CI or hits a merge
	// conflict. Zero disables automatic steward retries.
	StewardRetries int
	FindPR         PRFinder
	// PullRequests reaches one pull request on GitHub, to wait for its checks
	// and merge it. Without it, a pull request a run hands over stays open.
	PullRequests PullRequests
	// Reviews, when set, reads who reviewed a pull request once it merges,
	// for the dashboard.
	Reviews ReviewReader
	Post    Poster
	// Notify, when set, tells someone when a job pauses at an approval gate,
	// opens a pull request that waits for a person, or fails.
	Notify Notifier
	// Trigger, when set, starts linked child jobs requested by trigger steps.
	Trigger TriggerStarter
	// PublicURL, when set, links triggered child jobs back to their parent job.
	PublicURL string
	// GitHubToken, when set, gives each run its own token for its repository.
	// Without it, a runner uses its own GH_TOKEN.
	GitHubToken TokenMinter
	// Identity, when set, is the git author of every run, in place of Handle.
	// With a GitHub App it is the app's bot account, so commits show as the
	// app's and not a person's.
	Identity IdentityFinder
	// MCPTokens, when set, signs a run's agents in to the MCP servers that
	// use OAuth. Without it, a job whose agents use one fails.
	MCPTokens MCPTokenSource
	// CanAct, when set, says whether Machinist has accounts to run a job on
	// repository as a person: nil when it has. A runner shared with its
	// owner's teams takes a teammate's job only when its owner can act, so
	// the job never borrows the job owner's accounts on their machine.
	CanAct func(ctx context.Context, userID, repository string) error
	// PRInterval is the time between checks of open pull requests.
	PRInterval time.Duration
	Log        io.Writer
}

// runConfig is an immutable snapshot of the reloadable engine settings a run
// uses. Runs already queued before a reload keep the runConfig they started
// with.
type runConfig struct {
	factory     *factory.Factory
	runTimeout  time.Duration
	handle      string
	autoMerge   bool
	githubToken TokenMinter
	identity    IdentityFinder
}

type pinnedConfig struct {
	config    *runConfig
	updatedAt time.Time
}

type Engine struct {
	Options
	mu          sync.RWMutex
	pinned      map[string]pinnedConfig
	runConfigs  map[string]*runConfig
	now         func() time.Time
	sleep       func(context.Context, time.Duration) bool
	deliverNext time.Time
}

func New(options Options) *Engine {
	if options.Log == nil {
		options.Log = io.Discard
	}
	return &Engine{Options: options, now: time.Now}
}

func (e *Engine) snapshotLocked() *runConfig {
	return &runConfig{
		factory:     e.Factory,
		runTimeout:  e.RunTimeout,
		handle:      e.Handle,
		autoMerge:   e.AutoMerge,
		githubToken: e.GitHubToken,
		identity:    e.Identity,
	}
}

func (e *Engine) configForTicket(ticketID string, updatedAt time.Time) *runConfig {
	e.mu.RLock()
	pin, ok := e.pinned[ticketID]
	if !ok {
		cfg := e.snapshotLocked()
		e.mu.RUnlock()
		return cfg
	}
	if pin.updatedAt.Equal(updatedAt) {
		e.mu.RUnlock()
		return pin.config
	}
	e.mu.RUnlock()

	e.mu.Lock()
	defer e.mu.Unlock()
	if current, ok := e.pinned[ticketID]; ok && !current.updatedAt.Equal(updatedAt) {
		delete(e.pinned, ticketID)
	}
	return e.snapshotLocked()
}

func (e *Engine) takeConfigForTicket(ticketID string, updatedAt time.Time) *runConfig {
	e.mu.Lock()
	defer e.mu.Unlock()
	if pin, ok := e.pinned[ticketID]; ok {
		delete(e.pinned, ticketID)
		if pin.updatedAt.Equal(updatedAt) {
			return pin.config
		}
	}
	return e.snapshotLocked()
}

// PinnedFactory returns the factory a ticket was pinned to during a reload,
// or nil if the ticket uses the current factory or its generation changed.
func (e *Engine) PinnedFactory(ticketID string, updatedAt time.Time) *factory.Factory {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if pin, ok := e.pinned[ticketID]; ok && pin.updatedAt.Equal(updatedAt) {
		return pin.config.factory
	}
	return nil
}

// Unpin drops any reload pin for ticketID.
func (e *Engine) Unpin(ticketID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.pinned, ticketID)
}

// UnpinThrough drops any reload pin for ticketID recorded at or before at.
func (e *Engine) UnpinThrough(ticketID string, at time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if pin, ok := e.pinned[ticketID]; ok && !pin.updatedAt.After(at) {
		delete(e.pinned, ticketID)
	}
}

// UnpinBefore drops any reload pin for ticketID recorded strictly before at.
func (e *Engine) UnpinBefore(ticketID string, at time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if pin, ok := e.pinned[ticketID]; ok && pin.updatedAt.Before(at) {
		delete(e.pinned, ticketID)
	}
}

func (e *Engine) autoMerge() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.AutoMerge
}

func (e *Engine) stewardRetries() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.StewardRetries
}

func (e *Engine) githubToken() TokenMinter {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.GitHubToken
}

func (e *Engine) currentFactory() *factory.Factory {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.Factory
}

func (e *Engine) pinRunConfig(runID string, cfg *runConfig) {
	if runID == "" || cfg == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.runConfigs == nil {
		e.runConfigs = make(map[string]*runConfig)
	}
	e.runConfigs[runID] = cfg
}

func (e *Engine) unpinRunConfig(runID string) {
	if runID == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.runConfigs, runID)
}

func (e *Engine) configForRun(runID string) *runConfig {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if cfg := e.runConfigs[runID]; cfg != nil {
		return cfg
	}
	return e.snapshotLocked()
}

// factoryForRun returns the factory snapshot pinned when runID was assigned,
// falling back to the live factory if the run is unpinned (for example after a
// control-plane restart).
func (e *Engine) factoryForRun(runID string) *factory.Factory {
	return e.configForRun(runID).factory
}

func (e *Engine) pruneRunConfigs(ctx context.Context) {
	e.mu.RLock()
	if len(e.runConfigs) == 0 {
		e.mu.RUnlock()
		return
	}
	runIDs := make([]string, 0, len(e.runConfigs))
	for id := range e.runConfigs {
		runIDs = append(runIDs, id)
	}
	e.mu.RUnlock()

	var stale []string
	for _, id := range runIDs {
		run, err := e.Store.Run(ctx, id)
		if errors.Is(err, tickets.ErrNotFound) || (err == nil && run.Status != tickets.RunRunning) {
			stale = append(stale, id)
		}
	}
	if len(stale) == 0 {
		return
	}
	e.mu.Lock()
	for _, id := range stale {
		delete(e.runConfigs, id)
	}
	e.mu.Unlock()
}

// Reload swaps the engine's factory and reloadable config atomically while
// pinning every currently queued or awaiting-run ticket to the configuration
// it started with, tied to that ticket's current UpdatedAt generation.
func (e *Engine) Reload(queuedTickets []tickets.Ticket, loaded *factory.Factory, runTimeout time.Duration, handle string, autoMerge bool, stewardRetries int, tokens TokenMinter, identity IdentityFinder) {
	e.mu.Lock()
	defer e.mu.Unlock()
	previous := e.snapshotLocked()
	nextPinned := make(map[string]pinnedConfig, len(queuedTickets))
	for _, ticket := range queuedTickets {
		if existing, ok := e.pinned[ticket.ID]; ok && existing.updatedAt.Equal(ticket.UpdatedAt) {
			nextPinned[ticket.ID] = existing
		} else {
			nextPinned[ticket.ID] = pinnedConfig{config: previous, updatedAt: ticket.UpdatedAt}
		}
	}
	e.pinned = nextPinned
	e.Factory = loaded
	e.RunTimeout = runTimeout
	e.Handle = handle
	e.AutoMerge = autoMerge
	e.StewardRetries = stewardRetries
	e.GitHubToken = tokens
	e.Identity = identity
}

// Run advances tickets and posts messages until ctx ends. Posting has its own
// loop, so a slow GitHub cannot delay leases or new runs.
func (e *Engine) Run(ctx context.Context) {
	delivered := make(chan struct{})
	go func() { e.runDeliveries(ctx); close(delivered) }()
	defer func() { <-delivered }()
	checked := make(chan struct{})
	go func() { e.runPRChecks(ctx); close(checked) }()
	defer func() { <-checked }()
	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := e.Tick(ctx); err != nil && ctx.Err() == nil {
				fmt.Fprintf(e.Log, "machinist: engine: %v\n", err)
			}
		}
	}
}

// Tick expires lost leases, times out expired gates, delivers pending triggers,
// and queues a run for each ticket that needs one.
func (e *Engine) Tick(ctx context.Context) error {
	if err := e.expireLeases(ctx); err != nil {
		return err
	}
	expiredGates, err := e.Store.ExpireGates(ctx, e.now())
	if err != nil {
		return err
	}
	for _, ticket := range expiredGates {
		e.UnpinThrough(ticket.ID, ticket.UpdatedAt)
	}
	var failures []error
	if err := e.DeliverTriggers(ctx); err != nil {
		failures = append(failures, err)
	}
	waiting, err := e.Store.TicketsAwaitingRun(ctx)
	if err != nil {
		return errors.Join(append(failures, err)...)
	}
	for _, ticket := range waiting {
		if err := e.advance(ctx, ticket); err != nil {
			failures = append(failures, fmt.Errorf("ticket %s: %w", ticket.ID, err))
		}
	}
	return errors.Join(failures...)
}

func (e *Engine) advance(ctx context.Context, ticket tickets.Ticket) error {
	attempts, err := e.Store.TurnsSinceHuman(ctx, ticket.ID)
	if err != nil {
		return err
	}
	if attempts >= maxAttempts {
		message := fmt.Sprintf("Stopped after %d attempts, because the runner was lost each time.", maxAttempts)
		return e.apply(ctx, ticket.ID, tickets.StateWorking, tickets.Transition{State: tickets.StateFailed, Message: message})
	}
	cfg := e.configForTicket(ticket.ID, ticket.UpdatedAt)
	if _, ok := cfg.factory.Preset(ticket.Agent); !ok {
		return e.apply(ctx, ticket.ID, tickets.StateWorking, tickets.Transition{State: tickets.StateFailed, Message: missingPresetMessage(ticket.Agent)})
	}
	// The ticket can leave working between the listing and here. Then there is nothing to run.
	if _, err = e.Store.QueueRun(ctx, ticket.ID, protocol.StepsHarness); errors.Is(err, tickets.ErrNotWorking) {
		return nil
	}
	return err
}

func missingPresetMessage(preset string) string {
	return fmt.Sprintf("Preset %q is not in the factory.", preset)
}

// EffectiveRunsOn returns the host labels a job requires: ticket-level runs_on
// when set, otherwise the preset's runs_on.
func EffectiveRunsOn(preset factory.Preset, ticketRunsOn []string) []string {
	if len(ticketRunsOn) > 0 {
		return ticketRunsOn
	}
	return preset.RunsOn
}

// RunnerWindow is how long after its last contact a runner counts as online.
const RunnerWindow = 90 * time.Second

// jobNeeds is what a runner must have to take a job.
type jobNeeds struct {
	labels, images, features, harnesses []string
	// any is set when the job's preset is gone: any runner claims it, so
	// that it fails.
	any bool
}

// needsOf is what a runner must have to take ticket, in a project whose
// image is projectImage, under cfg.
func needsOf(cfg *runConfig, ticket tickets.Ticket, projectImage string) jobNeeds {
	if cfg.factory == nil {
		return jobNeeds{labels: ticket.RunsOn, images: []string{projectImage}}
	}
	preset, ok := cfg.factory.Preset(ticket.Agent)
	if !ok {
		return jobNeeds{any: true}
	}
	return jobNeeds{
		labels:    EffectiveRunsOn(preset, ticket.RunsOn),
		images:    preset.Images(projectImage),
		features:  cfg.factory.RequiredFeatures(preset),
		harnesses: cfg.factory.Needs(preset.WithOverride(ticket.Harness, ticket.Model)),
	}
}

// fits reports whether a runner with these labels, images, features and
// harnesses meets needs. A runner that did not probe its harnesses may have
// any.
func (needs jobNeeds) fits(labels, images, features, harnesses []string, probed bool) bool {
	return needs.fitsBesidesFeatures(labels, images, harnesses, probed) && (needs.any || HasAll(features, needs.features))
}

// fitsBesidesFeatures is fits for a runner whose features are unknown, such
// as one the fleet lists, which does not record them.
func (needs jobNeeds) fitsBesidesFeatures(labels, images, harnesses []string, probed bool) bool {
	if needs.any {
		return true
	}
	if !HasAll(labels, needs.labels) || !AllowsAll(images, needs.images) {
		return false
	}
	return !probed || HasAll(harnesses, needs.harnesses)
}

// Assign gives the oldest queued run for these harnesses and labels to a runner.
// It returns nil when there is no work.
//
// Every runner only claims jobs whose effective runs_on labels it advertises
// (an empty runs_on matches any runner). A probed runner, one that said which
// harnesses it has, also gets only jobs whose preset's agents it can run.
// A person's runner, named by owner, gets only the jobs tickets.MayClaim
// allows it. A job whose pipeline needs runner features (conditions, task
// files, hidden paths) goes only to a runner that lists them all, since an
// older one would run the pipeline wrongly. A job whose project names an
// image goes only to a runner whose images, the patterns it allows, match it.
//
// A runner shared with its owner's teams also takes a teammate's job, run as
// its owner, when none of the job owner's own runners is online with a free
// slot that fits it, and Machinist has accounts to run it as the runner's
// owner.
func (e *Engine) Assign(ctx context.Context, runnerName string, owner tickets.RunnerOwner, harnesses, labels []string, probed bool, features, images []string) (*runner.RunRequest, error) {
	e.mu.RLock()
	current := e.snapshotLocked()
	pinned := maps.Clone(e.pinned)
	e.mu.RUnlock()
	withRunners, err := e.Store.UsersWithRunners(ctx)
	if err != nil {
		return nil, err
	}
	projectImages, err := e.Store.ProjectImages(ctx)
	if err != nil {
		return nil, err
	}
	var teams []string
	if owner.TeamShared && owner.UserID != "" {
		if teams, err = e.userTeamIDs(ctx, owner.UserID); err != nil {
			return nil, err
		}
	}
	free := e.freeRunnerCheck(ctx, runnerName)
	acts := map[string]bool{}
	canAct := func(userID, repository string) bool {
		if e.CanAct == nil {
			return true
		}
		key := userID + "\x00" + repository
		if ok, seen := acts[key]; seen {
			return ok
		}
		acts[key] = e.CanAct(ctx, userID, repository) == nil
		return acts[key]
	}
	accept := func(ticket tickets.Ticket) (bool, string) {
		cfg := current
		if pin, ok := pinned[ticket.ID]; ok && pin.updatedAt.Equal(ticket.UpdatedAt) {
			cfg = pin.config
		}
		needs := needsOf(cfg, ticket, projectImages[ticket.ProjectID])
		job := tickets.JobOwner{UserID: ticket.OwnerUserID, TeamID: ticket.TeamID, HasRunner: withRunners[ticket.OwnerUserID]}
		ok, acting := tickets.MayClaim(owner, teams, job)
		if ok && acting != "" && job.HasRunner {
			// The job owner's own runner comes first.
			job.RunnerFree = free(ticket.OwnerUserID, needs)
			ok, acting = tickets.MayClaim(owner, teams, job)
		}
		if !ok || !needs.fits(labels, images, features, harnesses, probed) {
			return false, ""
		}
		if acting != "" && !canAct(acting, ticket.Repo) {
			return false, ""
		}
		return true, acting
	}
	claim, err := e.Store.ClaimRunAs(ctx, runnerName, harnesses, e.now().Add(LeaseDuration), accept)
	if err != nil || claim == nil {
		return nil, err
	}
	cfg := e.takeConfigForTicket(claim.Ticket.ID, claim.QueuedUpdatedAt)
	preset, ok := cfg.factory.Preset(claim.Ticket.Agent)
	if !ok {
		message := missingPresetMessage(claim.Ticket.Agent)
		return nil, e.completeRun(ctx, tickets.RunCompletion{RunID: claim.Run.ID, Status: tickets.RunFailed}, func(tickets.Ticket, string) tickets.Transition {
			return tickets.Transition{State: tickets.StateFailed, Message: message}
		})
	}
	timeout := cfg.runTimeout
	if preset.Timeout > 0 {
		timeout = preset.Timeout
	}
	timeoutMillis := timeout.Milliseconds()
	if claim.Ticket.RemainingTimeoutMillis != nil {
		if *claim.Ticket.RemainingTimeoutMillis <= 0 {
			message := "The job ran out of its run timeout budget before resuming."
			return nil, e.completeRun(ctx, tickets.RunCompletion{RunID: claim.Run.ID, Status: tickets.RunFailed}, func(tickets.Ticket, string) tickets.Transition {
				return tickets.Transition{State: tickets.StateFailed, Message: message}
			})
		}
		timeoutMillis = *claim.Ticket.RemainingTimeoutMillis
	}
	// A teammate's runner runs the job as its own owner, with their accounts.
	actor := cmp.Or(claim.Run.ActingUserID, claim.Ticket.OwnerUserID)
	whose := ""
	if claim.Run.ActingUserID != "" {
		whose = " for the owner of the teammate's runner that took the job"
	}
	token := ""
	provider := forge.ProviderOf(claim.Ticket.Repo)
	if cfg.githubToken != nil {
		token, err = cfg.githubToken(ctx, actor, claim.Ticket.Repo)
		if errors.Is(err, ErrNoGitHubApp) {
			token, err = "", nil
		}
		if err != nil {
			message := sentence(fmt.Sprintf("Machinist could not get %s token%s: %v", tokenNoun(provider), whose, err))
			return nil, e.completeRun(ctx, tickets.RunCompletion{RunID: claim.Run.ID, Status: tickets.RunFailed}, func(tickets.Ticket, string) tickets.Transition {
				return tickets.Transition{State: tickets.StateFailed, Message: message}
			})
		}
	}
	gitName, gitEmail := cfg.handle, BotEmail(cfg.handle)
	if cfg.identity != nil {
		name, email, err := cfg.identity(ctx, actor, claim.Ticket.Repo)
		if err == nil {
			gitName, gitEmail = name, email
		} else if !errors.Is(err, ErrNoGitHubApp) {
			message := sentence(fmt.Sprintf("Machinist could not look up the GitHub App's bot account: %v", err))
			return nil, e.completeRun(ctx, tickets.RunCompletion{RunID: claim.Run.ID, Status: tickets.RunFailed}, func(tickets.Ticket, string) tickets.Transition {
				return tickets.Transition{State: tickets.StateFailed, Message: message}
			})
		}
	}
	preset = preset.WithOverride(claim.Ticket.Harness, claim.Ticket.Model)
	steps := make([]runner.Step, len(preset.Steps))
	for index, step := range preset.Steps {
		steps[index] = preset.EffectiveStep(step)
	}
	var mcpTokens map[string]string
	if servers := cfg.factory.OAuthServers(preset); len(servers) > 0 {
		if e.MCPTokens == nil {
			err = errors.New("this Machinist keeps no MCP accounts: set MACHINIST_SECRET_KEY on the control plane")
		} else {
			mcpTokens, err = e.MCPTokens(ctx, actor, servers)
		}
		if err != nil {
			message := sentence(fmt.Sprintf("Machinist could not sign the job's agents in to their MCP servers%s: %v", whose, err))
			return nil, e.completeRun(ctx, tickets.RunCompletion{RunID: claim.Run.ID, Status: tickets.RunFailed}, func(tickets.Ticket, string) tickets.Transition {
				return tickets.Transition{State: tickets.StateFailed, Message: message}
			})
		}
	}
	var checkpoint *protocol.Checkpoint
	if claim.Run.ResumeFromStep != "" {
		checkpoint, err = e.Store.RunCheckpoint(ctx, claim.Run.CheckpointRunID)
		if err != nil {
			message := "Machinist could not load the saved checkpoint for this run."
			return nil, e.completeRun(ctx, tickets.RunCompletion{RunID: claim.Run.ID, Status: tickets.RunFailed}, func(tickets.Ticket, string) tickets.Transition {
				return tickets.Transition{State: tickets.StateFailed, Message: message}
			})
		}
	}
	var inputs map[string]string
	if len(claim.Ticket.Vars) > 0 {
		inputs = make(map[string]string, len(claim.Ticket.Vars))
		for name, value := range claim.Ticket.Vars {
			if name == "repo" {
				continue
			}
			inputs[name] = value
		}
		if len(inputs) == 0 {
			inputs = nil
		}
	}
	teamLabel, err := e.teamLabel(ctx, claim.Ticket.TeamID)
	if err != nil {
		return nil, err
	}
	teamLabels, err := e.teamLabels(ctx)
	if err != nil {
		return nil, err
	}
	e.pinRunConfig(claim.Run.ID, cfg)
	return &runner.RunRequest{
		RunID:          claim.Run.ID,
		TicketID:       claim.Ticket.ID,
		ParentTicketID: claim.Ticket.ParentTicketID,
		MergeSHA:       claim.Ticket.MergeSHA,
		Preset:         preset.Name,
		Repository:     claim.Ticket.Repo,
		Branch:         claim.Ticket.Branch(),
		BaseBranch:     claim.Ticket.BaseBranch,
		Vars:           map[string]string{"repo": claim.Ticket.Repo, "auto_merge": strconv.FormatBool(cfg.autoMerge)},
		Inputs:         inputs,
		Prompt:         tickets.RenderLog(claim.Entries),
		Files:          cfg.factory.RunFiles(features),
		Steps:          steps,
		TimeoutMillis:  timeoutMillis,
		GitName:        gitName,
		GitEmail:       gitEmail,
		GitHubToken:    token,
		MCPTokens:      mcpTokens,
		ResumeFromStep: claim.Run.ResumeFromStep,
		Checkpoint:     checkpoint,
		Budget:         preset.Budget,
		Keep:           slices.Clone(preset.Keep),
		Image:          preset.JobImage(projectImages[claim.Ticket.ProjectID]),
		TeamLabel:      teamLabel,
		TeamLabels:     teamLabels,
	}, nil
}

// userTeamIDs are the IDs of a person's teams while teams are on, or none.
func (e *Engine) userTeamIDs(ctx context.Context, userID string) ([]string, error) {
	if on, err := e.Store.TeamsEnabled(ctx); err != nil || !on {
		return nil, err
	}
	teams, err := e.Store.UserTeams(ctx, userID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(teams))
	for i, team := range teams {
		ids[i] = team.ID
	}
	return ids, nil
}

// freeRunnerCheck returns a check of whether one of a person's runners,
// other than the one asking for work, is online with a free slot and fits a
// job's needs. It reads the fleet once, the first time it is asked, and says
// a runner is free when it cannot, so a teammate's runner never takes a job
// on a guess.
func (e *Engine) freeRunnerCheck(ctx context.Context, asking string) func(userID string, needs jobNeeds) bool {
	var fleet []tickets.Runner
	var failed, read bool
	return func(userID string, needs jobNeeds) bool {
		if !read {
			read = true
			var err error
			if fleet, _, err = e.Store.Fleet(ctx); err != nil {
				fmt.Fprintf(e.Log, "machinist: engine: read the runners to share a job with a team: %v\n", err)
				failed = true
			}
		}
		if failed {
			return true
		}
		for _, candidate := range fleet {
			if candidate.Name == asking || candidate.OwnerUserID != userID {
				continue
			}
			online := candidate.StoppedAt == nil && e.now().Sub(candidate.LastContact) < RunnerWindow
			if online && len(candidate.Jobs) < max(candidate.Slots, 1) && needs.fitsBesidesFeatures(candidate.Labels, candidate.Images, candidate.Harnesses, candidate.Probed) {
				return true
			}
		}
		return false
	}
}

// teamLabel is the label of a job's team while teams are on, or empty.
func (e *Engine) teamLabel(ctx context.Context, teamID string) (string, error) {
	if teamID == "" {
		return "", nil
	}
	if on, err := e.Store.TeamsEnabled(ctx); err != nil || !on {
		return "", err
	}
	team, err := e.Store.Team(ctx, teamID)
	if errors.Is(err, tickets.ErrNotFound) {
		return "", nil
	}
	return team.Label, err
}

// teamLabels are every team's label while teams are on, or none.
func (e *Engine) teamLabels(ctx context.Context) ([]string, error) {
	if on, err := e.Store.TeamsEnabled(ctx); err != nil || !on {
		return nil, err
	}
	teams, err := e.Store.Teams(ctx)
	if err != nil {
		return nil, err
	}
	labels := make([]string, len(teams))
	for i, team := range teams {
		labels[i] = team.Label
	}
	return labels, nil
}

// AllowsAll reports whether a runner's allowed image patterns cover each of
// a job's images. An empty image is the runner's own, which it always runs.
func AllowsAll(patterns, images []string) bool {
	for _, image := range images {
		if image != "" && !config.ImageAllowed(patterns, image) {
			return false
		}
	}
	return true
}

// tokenNoun names the token a run on provider's host needs, after "a".
func tokenNoun(provider forge.Provider) string {
	if provider == forge.AzureDevOps {
		return "an Azure DevOps"
	}
	return "a GitHub"
}

// ErrNoGitHubApp means no GitHub App serves a job: the control plane has no
// shared app and its owner has none of their own.
var ErrNoGitHubApp = errors.New("no GitHub App serves this job, so its runs use the runner's GH_TOKEN")

// RunToken makes a new token for an active run's repository, and nothing
// else, so a run can last longer than one token.
func (e *Engine) RunToken(ctx context.Context, runID string) (string, error) {
	githubToken := e.githubToken()
	if githubToken == nil {
		return "", ErrNoGitHubApp
	}
	run, err := e.Store.Run(ctx, runID)
	if err != nil {
		return "", err
	}
	if run.Status != tickets.RunRunning {
		return "", tickets.ErrRunNotActive
	}
	ticket, err := e.Store.Ticket(ctx, run.TicketID)
	if err != nil {
		return "", err
	}
	return githubToken(ctx, cmp.Or(run.ActingUserID, ticket.OwnerUserID), ticket.Repo)
}

// RunMCPTokens makes new MCP access tokens for an active run, for those of
// servers that its pipeline's agents sign in to, so a run can outlast the
// tokens it started with.
func (e *Engine) RunMCPTokens(ctx context.Context, runID string, servers []string) (map[string]string, error) {
	if e.MCPTokens == nil {
		return map[string]string{}, nil
	}
	run, err := e.Store.Run(ctx, runID)
	if err != nil {
		return nil, err
	}
	if run.Status != tickets.RunRunning {
		return nil, tickets.ErrRunNotActive
	}
	ticket, err := e.Store.Ticket(ctx, run.TicketID)
	if err != nil {
		return nil, err
	}
	runFactory := e.factoryForRun(runID)
	if runFactory == nil {
		return map[string]string{}, nil
	}
	preset, ok := runFactory.Preset(ticket.Agent)
	if !ok {
		return map[string]string{}, nil
	}
	uses := runFactory.OAuthServers(preset)
	wanted := slices.DeleteFunc(slices.Clone(servers), func(server string) bool { return !slices.Contains(uses, server) })
	if len(wanted) == 0 {
		return map[string]string{}, nil
	}
	return e.MCPTokens(ctx, cmp.Or(run.ActingUserID, ticket.OwnerUserID), wanted)
}

// Heartbeat renews a run's lease and says whether the runner should stop it
// now or pause it before its next step.
func (e *Engine) Heartbeat(ctx context.Context, runID string) (tickets.LeaseSignal, error) {
	return e.Store.RenewLease(ctx, runID, e.now().Add(LeaseDuration))
}

// Complete records the end of a run and applies its row of the state table.
func (e *Engine) Complete(ctx context.Context, runID string, completion protocol.Completion) error {
	switch completion.State {
	case tickets.RunSucceeded, tickets.RunFailed, tickets.RunCancelled, tickets.RunTimedOut, tickets.RunWaiting, tickets.RunPaused:
	default:
		return fmt.Errorf("%w: unknown state %q", ErrInvalidCompletion, completion.State)
	}
	if len(completion.Patch) > protocol.MaxPatchBytes {
		return fmt.Errorf("%w: the patch is larger than %d bytes", ErrInvalidCompletion, protocol.MaxPatchBytes)
	}
	if completion.Checkpoint != nil && completion.Checkpoint.SizeBytes() > protocol.MaxPatchBytes {
		return fmt.Errorf("%w: the checkpoint is larger than %d bytes", ErrInvalidCompletion, protocol.MaxPatchBytes)
	}
	if len(completion.GateDetails) > protocol.MaxControlFileBytes {
		return fmt.Errorf("%w: gate details is larger than %d bytes", ErrInvalidCompletion, protocol.MaxControlFileBytes)
	}
	for _, trig := range completion.Triggers {
		if strings.TrimSpace(trig.Step) == "" || strings.TrimSpace(trig.Preset) == "" {
			return fmt.Errorf("%w: trigger step and preset are required", ErrInvalidCompletion)
		}
	}
	reason := completion.Error
	report := completion.Report
	if report != nil {
		if err := report.Validate(); err != nil {
			reason, report = err.Error(), nil
		}
	}
	var pr *PR
	var err error
	if completion.State != tickets.RunWaiting && completion.State != tickets.RunPaused {
		pr, err = e.findPR(ctx, runID)
		if err != nil {
			return err
		}
	}
	runStatus := completion.State
	checkpoint := completion.Checkpoint
	var remainingTimeoutMillis *int64
	var gateStepName string
	var pausedStep string
	var gate *runner.Gate
	var automationNoTimeout bool
	var loadedRun tickets.Run
	var loadedTicket tickets.Ticket
	var runLoaded bool
	loadRunAndTicket := func() error {
		if runLoaded {
			return nil
		}
		var loadErr error
		loadedRun, loadErr = e.Store.Run(ctx, runID)
		if loadErr != nil {
			return loadErr
		}
		loadedTicket, loadErr = e.Store.Ticket(ctx, loadedRun.TicketID)
		if loadErr != nil {
			return loadErr
		}
		runLoaded = true
		return nil
	}
	runFac := e.factoryForRun(runID)
	if completion.State == tickets.RunWaiting {
		gateStepName = completion.GateStep
		if gateStepName == "" && completion.Checkpoint != nil {
			gateStepName = completion.Checkpoint.FailedStep
		}
		if gateStepName == "" {
			for _, stage := range completion.Stages {
				if stage.State == protocol.StageWaiting {
					gateStepName = stage.Name
					break
				}
			}
		}
		if err := loadRunAndTicket(); err != nil {
			return err
		}
		gate = lookupGateIn(runFac, loadedTicket.Agent, gateStepName)
		if loadedTicket.Automation() && (gate == nil || gate.TimeoutMillis <= 0) {
			automationNoTimeout = true
			runStatus = tickets.RunFailed
			checkpoint = nil
		} else {
			remainingTimeoutMillis = e.remainingBudgetMillisFor(loadedRun, loadedTicket)
		}
	}
	if completion.State == tickets.RunPaused {
		pausedStep = completion.PausedStep
		if pausedStep == "" && completion.Checkpoint != nil {
			pausedStep = completion.Checkpoint.FailedStep
		}
		if completion.Checkpoint == nil || pausedStep == "" {
			// Nothing to resume from: the job cannot stay paused.
			runStatus = tickets.RunFailed
			reason = "the run paused without saving a checkpoint to resume from"
			checkpoint = nil
		} else {
			if err := loadRunAndTicket(); err != nil {
				return err
			}
			remainingTimeoutMillis = e.remainingBudgetMillisFor(loadedRun, loadedTicket)
		}
	}
	var reviews *tickets.Reviews
	if pr != nil && pr.Merged {
		mergedAt := pr.ChangedAt
		if mergedAt.IsZero() {
			mergedAt = e.now()
		}
		if reviews, err = e.readReviews(ctx, runID, pr.Number, mergedAt); err != nil {
			return err
		}
	}
	runReport := report
	if runStatus == tickets.RunSucceeded {
		runReport = reached(report, pr)
	}
	failedStep := completion.FailedStep
	if automationNoTimeout {
		failedStep = gateStepName
	} else if runStatus == tickets.RunFailed || runStatus == tickets.RunTimedOut {
		if failedStep == "" && completion.Checkpoint != nil {
			failedStep = completion.Checkpoint.FailedStep
		}
		if failedStep == "" {
			for _, stage := range completion.Stages {
				if stage.State == tickets.RunFailed || stage.State == tickets.RunTimedOut {
					failedStep = stage.Name
					break
				}
			}
		}
	}
	var stepTriggers []tickets.PendingTrigger
	var onMergeTriggers []tickets.PendingTrigger
	wantStepTriggers := len(completion.Triggers) > 0 && (runStatus == tickets.RunSucceeded || runStatus == tickets.RunWaiting || runStatus == tickets.RunPaused)
	wantOnMerge := pr != nil && pr.Merged && runStatus == tickets.RunSucceeded
	if wantStepTriggers || wantOnMerge {
		if err := loadRunAndTicket(); err != nil {
			return err
		}
		if loadedRun.Kind == tickets.RunKindAgent && loadedRun.Status == tickets.RunRunning && !loadedRun.CancelRequested && loadedTicket.State == tickets.StateWorking {
			if wantStepTriggers {
				stopStep := gateStepName
				if runStatus == tickets.RunPaused {
					stopStep = pausedStep
				}
				stepTriggers = e.resolveTriggers(ctx, runFac, loadedTicket, loadedRun, runStatus, stopStep, completion.Triggers)
			}
			if wantOnMerge {
				onMergeTriggers = e.resolveOnMerge(ctx, runFac, loadedTicket, pr.MergeSHA)
			}
		}
	}
	var enqueuedTriggers int
	ticket, transitioned, err := e.completeRunWithResult(ctx, tickets.RunCompletion{RunID: runID, Status: runStatus, Report: runReport, Tokens: completion.Tokens, Cost: completion.Cost, Stages: completion.Stages, Patch: completion.Patch, FailedStep: failedStep, PausedStep: pausedStep, Checkpoint: checkpoint}, func(ticket tickets.Ticket, status string) tickets.Transition {
		enqueuedTriggers = 0
		if automationNoTimeout {
			return tickets.Transition{
				State:   tickets.StateFailed,
				Message: fmt.Sprintf("Gate %q has no timeout and cannot pause an automated job.", gateStepName),
			}
		}
		transition := decide(status, report, reason, pr)
		if transition.State == tickets.StateWaiting {
			if remainingTimeoutMillis != nil {
				transition.RemainingTimeoutMillis = remainingTimeoutMillis
			}
			now := e.now()
			waitingSince := now
			gateInfo := &tickets.Gate{
				Step:         gateStepName,
				Details:      completion.GateDetails,
				WaitingSince: &waitingSince,
			}
			if gate != nil {
				gateInfo.Message = gate.Message
				if gate.TimeoutMillis > 0 {
					timeoutAt := now.Add(time.Duration(gate.TimeoutMillis) * time.Millisecond)
					gateInfo.TimeoutAt = &timeoutAt
				}
			}
			transition.Gate = gateInfo
		}
		if transition.State == tickets.StatePaused {
			transition.Message = fmt.Sprintf("Paused before step %s.", pausedStep)
			transition.RemainingTimeoutMillis = remainingTimeoutMillis
		}
		if transition.State == tickets.StateFailed && len(completion.Patch) > 0 {
			transition.Message = sentence(transition.Message) + " " + PatchSaved
		}
		if pr != nil && ticket.PRNumber == 0 {
			transition.FirstPR = e.firstPR(ticket, pr.Number)
		}
		if transition.State == tickets.StatePRReady && completion.Ship != nil {
			transition.Shipping = e.startWatch(*completion.Ship, completion.Stages)
		}
		if completion.Ship != nil && (transition.State == tickets.StatePRReady || transition.State == tickets.StateDone) {
			transition.MergeGate = mergeGateOf(*completion.Ship)
		}
		if transition.MergedAt != nil {
			transition.Reviews = reviews
		}
		if transition.State != tickets.StateFailed && transition.State != tickets.StateCancelled {
			if (status == tickets.RunSucceeded || status == tickets.RunWaiting || status == tickets.RunPaused) && len(stepTriggers) > 0 {
				transition.Triggers = append(transition.Triggers, stepTriggers...)
			}
			if transition.MergedAt != nil && pr != nil && pr.Merged && len(onMergeTriggers) > 0 {
				transition.Triggers = append(transition.Triggers, onMergeTriggers...)
			}
		}
		enqueuedTriggers = len(transition.Triggers)
		return transition
	})
	if err == nil || errors.Is(err, tickets.ErrRunNotActive) || errors.Is(err, tickets.ErrNotFound) {
		e.unpinRunConfig(runID)
	}
	if err != nil {
		return err
	}
	if transitioned && enqueuedTriggers > 0 {
		e.deliverTriggersBestEffort(ctx, ticket.ID)
	}
	return nil
}

// presetStepIndex is the index of the step at the top of steps that is
// name, or holds it as a group's branch or a loop's step, or -1.
func presetStepIndex(steps []runner.Step, name string) int {
	return runner.TopStep(steps, name)
}

// holdsGate reports whether step is a gate or a loop with a gate among its
// steps: where a run may pause.
func holdsGate(step runner.Step) bool {
	return step.Gate != nil || (step.Loop != nil && slices.ContainsFunc(step.Loop.Steps, func(inner runner.Step) bool { return inner.Gate != nil }))
}

// resolveTriggers keeps the triggers a run may make. gateStepName is the gate
// a waiting run stopped at, or the step a paused run stopped before.
func (e *Engine) resolveTriggers(ctx context.Context, fac *factory.Factory, parent tickets.Ticket, run tickets.Run, runStatus, gateStepName string, triggers []protocol.TriggerRequest) []tickets.PendingTrigger {
	if len(triggers) == 0 {
		return nil
	}
	if fac == nil {
		fmt.Fprintf(e.Log, "machinist: ignoring triggers for job %s run %s: factory is not configured\n", parent.ID, run.ID)
		return nil
	}
	parentPreset, ok := fac.Preset(parent.Agent)
	if !ok {
		fmt.Fprintf(e.Log, "machinist: ignoring triggers for job %s run %s: parent preset %q not found\n", parent.ID, run.ID, parent.Agent)
		return nil
	}
	minStepIdx := 0
	// search is where the next gate may be: a run resumed among a loop's
	// steps may pause in that loop again, or end it and go on.
	search := 0
	if run.ResumeFromStep != "" {
		minStepIdx = presetStepIndex(parentPreset.Steps, run.ResumeFromStep)
		if minStepIdx < 0 {
			fmt.Fprintf(e.Log, "machinist: ignoring triggers for job %s run %s: resume step %q not in preset %q\n", parent.ID, run.ID, run.ResumeFromStep, parent.Agent)
			return nil
		}
		search = minStepIdx
		if parentPreset.Steps[minStepIdx].Name != run.ResumeFromStep {
			search++
		}
	}
	maxStepIdx := len(parentPreset.Steps)
	for i := search; i < len(parentPreset.Steps); i++ {
		if holdsGate(parentPreset.Steps[i]) {
			maxStepIdx = i
			break
		}
	}
	if runStatus == tickets.RunPaused {
		// A paused run went no further than the step it stopped before.
		if pausedIdx := presetStepIndex(parentPreset.Steps, gateStepName); pausedIdx >= minStepIdx && pausedIdx < maxStepIdx {
			maxStepIdx = pausedIdx
		}
	}
	if runStatus == tickets.RunWaiting {
		gateIdx := presetStepIndex(parentPreset.Steps, gateStepName)
		if gateStepName == "" || gateIdx < minStepIdx || !holdsGate(parentPreset.Steps[gateIdx]) {
			fmt.Fprintf(e.Log, "machinist: ignoring triggers for job %s run %s: waiting gate step %q not declared in preset %q\n", parent.ID, run.ID, gateStepName, parent.Agent)
			return nil
		}
		if gateIdx < search {
			// It paused again in the loop it resumed in, before any trigger.
			maxStepIdx = gateIdx
		} else if gateIdx != maxStepIdx {
			fmt.Fprintf(e.Log, "machinist: ignoring triggers for job %s run %s: waiting gate step %q skipped earlier gate %q in preset %q\n", parent.ID, run.ID, gateStepName, parentPreset.Steps[maxStepIdx].Name, parent.Agent)
			return nil
		}
	}
	allowed := make(map[string]*runner.Trigger)
	for _, step := range parentPreset.Steps[minStepIdx:maxStepIdx] {
		if step.Trigger != nil {
			allowed[step.Name] = step.Trigger
		}
	}

	var promptLoaded bool
	prompt := parent.Title
	parentURL := e.parentJobURL(parent.ID)
	seen := make(map[string]struct{}, len(triggers))
	var pending []tickets.PendingTrigger
	for _, trig := range triggers {
		if _, dup := seen[trig.Step]; dup {
			continue
		}
		seen[trig.Step] = struct{}{}
		declared, ok := allowed[trig.Step]
		if !ok {
			fmt.Fprintf(e.Log, "machinist: ignoring unauthorized trigger step %q for job %s run %s (preset %q)\n", trig.Step, parent.ID, run.ID, parent.Agent)
			continue
		}
		if trig.Preset != declared.Preset || !maps.Equal(trig.Vars, declared.Vars) {
			fmt.Fprintf(e.Log, "machinist: ignoring mismatched trigger step %q for job %s run %s (got preset %q, want %q)\n", trig.Step, parent.ID, run.ID, trig.Preset, declared.Preset)
			continue
		}
		targetPreset, ok := fac.Preset(declared.Preset)
		if !ok {
			fmt.Fprintf(e.Log, "machinist: ignoring trigger step %q for job %s run %s: target preset %q not found\n", trig.Step, parent.ID, run.ID, declared.Preset)
			continue
		}
		if !promptLoaded {
			prompt = e.parentPrompt(ctx, parent)
			promptLoaded = true
		}
		childVars := buildChildVars(parent.Vars, targetPreset, declared.Vars)
		pending = append(pending, tickets.PendingTrigger{
			SourceKey:      "trigger:" + run.ID + ":" + trig.Step,
			ParentTicketID: parent.ID,
			Preset:         declared.Preset,
			Repo:           parent.Repo,
			Prompt:         prompt,
			Vars:           childVars,
			SourceURL:      parentURL,
			CreatedBy:      tickets.OriginTrigger,
		})
	}
	return pending
}

func (e *Engine) hasOnMerge(presetName string) bool {
	fac := e.currentFactory()
	if fac == nil {
		return false
	}
	preset, ok := fac.Preset(presetName)
	return ok && len(preset.OnMerge) > 0
}

func (e *Engine) resolveOnMerge(ctx context.Context, fac *factory.Factory, parent tickets.Ticket, mergeSHA string) []tickets.PendingTrigger {
	if parent.State == tickets.StateCancelled || fac == nil {
		return nil
	}
	parentPreset, ok := fac.Preset(parent.Agent)
	if !ok || len(parentPreset.OnMerge) == 0 {
		return nil
	}
	prompt := e.parentPrompt(ctx, parent)
	parentURL := e.parentJobURL(parent.ID)
	sha := strings.TrimSpace(mergeSHA)
	var pending []tickets.PendingTrigger
	for idx, spec := range parentPreset.OnMerge {
		targetPreset, ok := fac.Preset(spec.Preset)
		if !ok {
			fmt.Fprintf(e.Log, "machinist: ignoring on_merge[%d] for job %s: target preset %q not found\n", idx, parent.ID, spec.Preset)
			continue
		}
		childVars := buildChildVars(parent.Vars, targetPreset, spec.Vars)
		pending = append(pending, tickets.PendingTrigger{
			SourceKey:      fmt.Sprintf("on_merge:%s:%d:%s", parent.ID, idx, spec.Preset),
			ParentTicketID: parent.ID,
			Preset:         spec.Preset,
			Repo:           parent.Repo,
			Prompt:         prompt,
			Vars:           childVars,
			MergeSHA:       sha,
			SourceURL:      parentURL,
			CreatedBy:      tickets.OriginTrigger,
		})
	}
	return pending
}

// DeliverTriggers creates child jobs for every undelivered pending trigger or
// on_merge intent. Transient failures leave rows pending for the next leader
// tick; each trigger is delivered idempotently via its SourceKey.
func (e *Engine) DeliverTriggers(ctx context.Context) error {
	if e.Trigger == nil {
		return nil
	}
	pending, err := e.Store.PendingTriggers(ctx)
	if err != nil {
		return err
	}
	return e.deliverPendingTriggers(ctx, pending)
}

func (e *Engine) deliverTriggersBestEffort(ctx context.Context, parentTicketID string) {
	if e.Trigger == nil || ctx.Err() != nil {
		return
	}
	pending, err := e.Store.PendingTriggersForParent(ctx, parentTicketID)
	if err != nil {
		if ctx.Err() == nil {
			fmt.Fprintf(e.Log, "machinist: load pending triggers for job %s: %v\n", parentTicketID, err)
		}
		return
	}
	_ = e.deliverPendingTriggers(ctx, pending)
}

func (e *Engine) deliverPendingTriggers(ctx context.Context, pending []tickets.PendingTrigger) error {
	if e.Trigger == nil || len(pending) == 0 {
		return nil
	}
	var failures []error
	for _, item := range pending {
		if ctx.Err() != nil {
			failures = append(failures, ctx.Err())
			break
		}
		_, _, err := e.Trigger(ctx, TriggerRequest{
			Key:            item.SourceKey,
			Preset:         item.Preset,
			Repo:           item.Repo,
			Prompt:         item.Prompt,
			Vars:           item.Vars,
			ParentTicketID: item.ParentTicketID,
			MergeSHA:       item.MergeSHA,
			SourceURL:      item.SourceURL,
			By:             item.CreatedBy,
		})
		if err != nil {
			if errors.Is(err, ErrPermanentTrigger) {
				fmt.Fprintf(e.Log, "machinist: drop invalid trigger %s -> preset %s for job %s: %v\n", item.SourceKey, item.Preset, item.ParentTicketID, err)
				if markErr := e.Store.MarkTriggerDelivered(ctx, item.SourceKey); markErr != nil {
					failures = append(failures, fmt.Errorf("mark dropped trigger %s: %w", item.SourceKey, markErr))
				}
				continue
			}
			fmt.Fprintf(e.Log, "machinist: trigger %s -> preset %s for job %s: %v\n", item.SourceKey, item.Preset, item.ParentTicketID, err)
			failures = append(failures, fmt.Errorf("trigger %s: %w", item.SourceKey, err))
			continue
		}
		if err := e.Store.MarkTriggerDelivered(ctx, item.SourceKey); err != nil {
			failures = append(failures, fmt.Errorf("mark trigger %s delivered: %w", item.SourceKey, err))
		}
	}
	return errors.Join(failures...)
}

func (e *Engine) parentPrompt(ctx context.Context, parent tickets.Ticket) string {
	prompt := parent.Title
	if entries, err := e.Store.Entries(ctx, parent.ID); err == nil {
		for _, entry := range entries {
			if entry.Kind == tickets.EntryRequest && strings.TrimSpace(entry.Body) != "" {
				return entry.Body
			}
		}
	}
	return prompt
}

func (e *Engine) parentJobURL(ticketID string) string {
	if base := strings.TrimRight(strings.TrimSpace(e.PublicURL), "/"); base != "" {
		return base + "/#/jobs/" + url.PathEscape(ticketID)
	}
	return ""
}

func buildChildVars(parentVars map[string]string, targetPreset factory.Preset, overrideVars map[string]string) map[string]string {
	childVars := make(map[string]string)
	for name, value := range parentVars {
		if _, hasInput := targetPreset.Inputs[name]; hasInput {
			childVars[name] = value
		}
	}
	maps.Copy(childVars, overrideVars)
	if len(childVars) == 0 {
		return nil
	}
	return childVars
}

func lookupGateIn(fac *factory.Factory, presetName, stepName string) *runner.Gate {
	if stepName == "" || fac == nil {
		return nil
	}
	preset, ok := fac.Preset(presetName)
	if !ok {
		return nil
	}
	if step, ok := runner.FindStep(preset.Steps, stepName); ok && step.Gate != nil {
		copied := *step.Gate
		return &copied
	}
	return nil
}

func (e *Engine) remainingBudgetMillisFor(run tickets.Run, ticket tickets.Ticket) *int64 {
	if run.StartedAt == nil {
		return nil
	}
	var budget int64
	if ticket.RemainingTimeoutMillis != nil {
		budget = *ticket.RemainingTimeoutMillis
	} else {
		cfg := e.configForRun(run.ID)
		timeout := cfg.runTimeout
		if cfg.factory != nil {
			if preset, ok := cfg.factory.Preset(ticket.Agent); ok && preset.Timeout > 0 {
				timeout = preset.Timeout
			}
		}
		budget = timeout.Milliseconds()
		if budget <= 0 {
			return nil
		}
	}
	elapsed := max(e.now().Sub(*run.StartedAt).Milliseconds(), 0)
	remaining := max(budget-elapsed, 0)
	return &remaining
}

func mergeGateOf(request protocol.Ship) *tickets.MergeGate {
	decision := strings.TrimSpace(request.MergeGateDecision)
	risk := strings.TrimSpace(request.MergeGateRisk)
	reason := strings.TrimSpace(request.MergeGateReason)
	if decision == "" && risk == "" && reason == "" {
		return nil
	}
	return &tickets.MergeGate{
		Decision: decision,
		Risk:     risk,
		Reason:   reason,
	}
}

func (e *Engine) apply(ctx context.Context, ticketID, from string, transition tickets.Transition) error {
	ticket, applied, err := e.Store.Apply(ctx, ticketID, from, transition)
	if err == nil && applied {
		e.notifyIfNeeded(ticket)
	}
	return err
}

func (e *Engine) completeRun(ctx context.Context, completion tickets.RunCompletion, decide func(tickets.Ticket, string) tickets.Transition) error {
	_, _, err := e.completeRunWithResult(ctx, completion, decide)
	return err
}

func (e *Engine) completeRunWithResult(ctx context.Context, completion tickets.RunCompletion, decide func(tickets.Ticket, string) tickets.Transition) (tickets.Ticket, bool, error) {
	ticket, transitioned, err := e.Store.CompleteRun(ctx, completion, decide)
	if err == nil && transitioned {
		e.notifyIfNeeded(ticket)
	}
	return ticket, transitioned, err
}

func (e *Engine) setShipping(ctx context.Context, listed tickets.Ticket, shipped tickets.Shipped) error {
	_, _, err := e.setShippingWithResult(ctx, listed, shipped)
	return err
}

func (e *Engine) setShippingWithResult(ctx context.Context, listed tickets.Ticket, shipped tickets.Shipped) (tickets.Ticket, bool, error) {
	ticket, changed, err := e.Store.SetShipping(ctx, listed, shipped)
	if err == nil && changed {
		e.notifyIfNeeded(ticket)
	}
	return ticket, changed, err
}

func (e *Engine) notifyIfNeeded(ticket tickets.Ticket) {
	if e.Notify == nil || !needsPerson(ticket) {
		return
	}
	e.Notify.Notify(ticket)
}

// PatchSaved is what a failed job whose change was saved as a patch tells the
// person, so they can recover the work without paying for the agent again.
const PatchSaved = "The change is saved as a patch: download it from the job page and apply it with git am."

// sentence ends text with a full stop, unless it has one, so another can follow.
func sentence(text string) string {
	text = strings.TrimSpace(text)
	if strings.HasSuffix(text, ".") || strings.HasSuffix(text, "…") {
		return text
	}
	return text + "."
}

// reached labels a run's report with what its pull request reached when the
// run ended. A step that opens or merges a pull request reports no change,
// because only the control plane can see what became of it.
func reached(report *protocol.Report, pr *PR) *protocol.Report {
	if report == nil || report.Outcome != protocol.OutcomeNoChange || pr == nil {
		return report
	}
	labelled := *report
	switch {
	case pr.Merged:
		labelled.Outcome = protocol.OutcomeMerged
	case !pr.Closed:
		labelled.Outcome = protocol.OutcomePRReady
	}
	return &labelled
}

func (e *Engine) firstPR(ticket tickets.Ticket, number int) *tickets.FirstPR {
	first := &tickets.FirstPR{}
	if ticket.IssueNumber != 0 {
		first.Link = "Opened a PR: " + forge.PullRequestURL(ticket.Repo, number)
	}
	return first
}

// findPR looks up the ticket's PR after an agent run. An error is returned to
// the runner, which retries, so a passing GitHub failure cannot lose a report.
func (e *Engine) findPR(ctx context.Context, runID string) (*PR, error) {
	if e.FindPR == nil {
		return nil, nil
	}
	run, err := e.Store.Run(ctx, runID)
	if err != nil {
		return nil, err
	}
	if run.Kind != tickets.RunKindAgent || run.Status != tickets.RunRunning {
		return nil, nil
	}
	ticket, err := e.Store.Ticket(ctx, run.TicketID)
	if err != nil {
		return nil, err
	}
	pr, err := e.FindPR(forge.ForOwner(ctx, ticket.OwnerUserID), ticket.Repo, ticket.Branch())
	if err != nil || pr == nil {
		return nil, err
	}
	// Every run of a ticket reuses the same branch. When a rerun or reply
	// cleared an already-merged or closed PR, ignore that historical PR (and
	// any older one) unless it is currently attached or open again.
	if (pr.Closed || pr.Merged) && pr.Number != ticket.PRNumber && pr.Number <= ticket.PreviousPRNumber {
		return nil, nil
	}
	return pr, nil
}

// readReviews reads the reviews of a run's merged pull request up to mergedAt.
// Nil means they were not read.
func (e *Engine) readReviews(ctx context.Context, runID string, number int, mergedAt time.Time) (*tickets.Reviews, error) {
	if e.Reviews == nil {
		return nil, nil
	}
	run, err := e.Store.Run(ctx, runID)
	if err != nil {
		return nil, err
	}
	ticket, err := e.Store.Ticket(ctx, run.TicketID)
	if err != nil {
		return nil, err
	}
	reviews, err := e.Reviews(forge.ForOwner(ctx, ticket.OwnerUserID), ticket.Repo, number, mergedAt)
	if err != nil {
		return nil, err
	}
	return &reviews, nil
}

// decide is the state table for the end of a run. A job ends done (with a pull
// request or without one), needing a person's answer, waiting at a gate,
// paused, or failed.
func decide(status string, report *protocol.Report, reason string, pr *PR) tickets.Transition {
	transition := tickets.Transition{}
	if pr != nil {
		transition.PRNumber = pr.Number
		if !pr.OpenedAt.IsZero() {
			opened := pr.OpenedAt
			transition.PROpenedAt = &opened
		}
	}
	if status == tickets.RunInterrupted {
		transition.State = tickets.StateWorking
		return transition
	}
	if status == tickets.RunPaused {
		transition.State = tickets.StatePaused
		return transition
	}
	if status == tickets.RunWaiting {
		transition.State = tickets.StateWaiting
		if report != nil {
			transition.Report = report.Outcome + ": " + report.Summary
			transition.Message = report.Summary
		}
		return transition
	}
	if status != tickets.RunSucceeded {
		transition.State = tickets.StateFailed
		if report != nil {
			transition.Report = report.Outcome + ": " + report.Summary
			transition.Message = report.Summary
			return transition
		}
		if reason == "" {
			reason = status
		}
		transition.Message = "The run ended without a report: " + reason
		return transition
	}
	if report == nil {
		if reason == "" {
			reason = status
		}
		transition.State = tickets.StateFailed
		transition.Message = "The run ended without a report: " + reason
		return transition
	}
	transition.Report = report.Outcome + ": " + report.Summary
	switch report.Outcome {
	case protocol.OutcomePRReady:
		if pr != nil && !pr.Closed {
			transition.State = tickets.StatePRReady
		} else {
			transition.State = tickets.StateFailed
			transition.Message = "Reported a PR but none is open for this branch."
		}
	case protocol.OutcomeNoChange:
		// A step that opened a pull request and left it for a person reports
		// nothing more: the open pull request is what makes the job pr_ready.
		// The runner cannot tell what became of the pull request, so the
		// report is labelled with what the job reached.
		transition.State, transition.Message = tickets.StateDone, report.Summary
		if pr != nil && !pr.Closed && !pr.Merged {
			transition.State = tickets.StatePRReady
			transition.Report = protocol.OutcomePRReady + ": " + report.Summary
		}
		if pr != nil && pr.Merged {
			transition.Report = "merged: " + report.Summary
			at := pr.ChangedAt
			if at.IsZero() {
				at = time.Now()
			}
			transition.MergedAt = &at
		}
	case protocol.OutcomeNeedsInput:
		// A step asked a person something. The job waits for the answer,
		// which runs it again, even when it has an open pull request: that is
		// followed until it merges or closes, but not watched for conflicts,
		// since PR Steward cannot answer the question. The issues it waits on,
		// if it named them, run it again once done.
		transition.State, transition.Message, transition.WaitsOn = tickets.StateNeedsInput, report.Summary, report.WaitsOn
		transition.PROpen = pr != nil && !pr.Closed && !pr.Merged
	default:
		transition.State, transition.Message = tickets.StateFailed, report.Summary
	}
	return transition
}

// HasAll says whether have holds every name in want.
func HasAll(have, want []string) bool {
	for _, name := range want {
		if !slices.Contains(have, name) {
			return false
		}
	}
	return true
}
