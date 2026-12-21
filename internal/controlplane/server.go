// Package controlplane serves the HTTP API and owns the ticket engine.
package controlplane

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"mime"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/engine"
	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/forge"
	"github.com/owainlewis/machinist/internal/ghclient"
	"github.com/owainlewis/machinist/internal/githubapp"
	"github.com/owainlewis/machinist/internal/runner"
	"github.com/owainlewis/machinist/internal/secretbox"
	"github.com/owainlewis/machinist/internal/ship"
	"github.com/owainlewis/machinist/internal/sources"
	"github.com/owainlewis/machinist/internal/tickets"
)

//go:embed all:web/dist
var webAssets embed.FS

const (
	maxRequestBytes               = 1 << 20
	httpShutdownTimeout           = 6 * time.Second
	backgroundShutdownTimeout     = 2 * time.Second
	webhookShutdownTimeout        = 2 * time.Second
	httpReadHeaderTimeout         = 5 * time.Second
	httpReadTimeout               = 30 * time.Second
	httpWriteTimeout              = 120 * time.Second
	httpIdleTimeout               = 60 * time.Second
	defaultRetentionPruneInterval = time.Hour
)

// Server is the one control plane of a deployment. It never starts an agent.
type Server struct {
	mu       sync.RWMutex
	reloadMu sync.Mutex
	config   config.Config
	store    *tickets.Store
	engine   *engine.Engine
	client   *ghclient.Client
	// azure reaches Azure DevOps, when azure_devops is on.
	azure    *azureDevOps
	intake   *sources.Intake
	schedule *sources.Schedule
	version  string
	log      io.Writer
	// linear takes work from Linear, when it is on.
	linear        *sources.Poller
	linearChanged chan struct{}
	// githubIssues takes work from GitHub Issues, when it is on.
	githubIssues        *sources.Poller
	githubIssuesChanged chan struct{}
	// boards take work from each organization's Azure Boards, when it is on.
	boards  []*sources.Poller
	now     func() time.Time
	presets []presetView
	factory *factory.Factory
	// app is the shared GitHub App, github.app, or nil when there is none.
	app        githubApp
	appKeyHash [32]byte
	// userApps are the apps in github.user_apps, by login.
	userApps []*userApp
	// githubApps is what acts on GitHub for each person, or nil for nothing:
	// runs then use their runner's GH_TOKEN.
	githubApps  *githubApps
	csrf        *http.CrossOriginProtection
	authLimiter *ipRateLimiter
	// passwordAttempts limits password sign-ins per email address, and
	// passwordResets the reset links sent to each.
	passwordAttempts *ipRateLimiter
	passwordResets   *ipRateLimiter
	// twoFactorAttempts limits the codes tried for each member.
	twoFactorAttempts *ipRateLimiter
	// twoFactorRule remembers, briefly, whether admins require two-factor
	// authentication, which every request from a member asks.
	twoFactorRule      twoFactorRule
	auditLog           *auditLogger
	githubOAuthBase    string
	githubAPIBase      string
	microsoftLoginBase string
	oauthHTTPClient    *http.Client
	// secrets seal the tokens people link to their accounts; nil without
	// MACHINIST_SECRET_KEY, which turns linking tokens off.
	secrets *secretbox.Box
	// mcp keeps the accounts connected to MCP servers that sign in with
	// OAuth; nil without MACHINIST_SECRET_KEY.
	mcp *mcpAccounts
	// mailer sends invite links as config.yaml's email section sets up; nil
	// without one, when an admin may set up email in the web app instead.
	mailer mailer
	// newMailer makes the mailer for email set up in the web app; tests
	// replace it.
	newMailer              func(config.Email) mailer
	githubCache            githubLookupCache
	githubSem              chan struct{}
	leaderCfg              leaderConfig
	bgWorkers              func(context.Context)
	retentionPruneInterval time.Duration
	webhookShutdownTimeout time.Duration
	// factoryRevision is the revision of the pipelines in the database this
	// control plane last built from. reloadMu guards it.
	factoryRevision int64
}

type serverState struct {
	config       config.Config
	factory      *factory.Factory
	presets      []presetView
	app          githubApp
	appKeyHash   [32]byte
	userApps     []*userApp
	linear       *sources.Poller
	githubIssues *sources.Poller
}

func (s *Server) state() serverState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return serverState{
		config:       s.config,
		factory:      s.factory,
		presets:      s.presets,
		app:          s.app,
		appKeyHash:   s.appKeyHash,
		userApps:     s.userApps,
		linear:       s.linear,
		githubIssues: s.githubIssues,
	}
}

func (s *Server) notifyLinear() {
	if s.linearChanged == nil {
		return
	}
	select {
	case s.linearChanged <- struct{}{}:
	default:
	}
}

func (s *Server) notifyGitHubIssues() {
	if s.githubIssuesChanged == nil {
		return
	}
	select {
	case s.githubIssuesChanged <- struct{}{}:
	default:
	}
}

func (s *Server) runPoller(ctx context.Context, current func() *sources.Poller, changed <-chan struct{}) {
	for {
		poller := current()
		if poller == nil {
			select {
			case <-ctx.Done():
				return
			case <-changed:
				continue
			}
		}
		pollCtx, cancelPoll := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			poller.Run(pollCtx)
			close(done)
		}()
		select {
		case <-ctx.Done():
			cancelPoll()
			<-done
			return
		case <-changed:
			cancelPoll()
			<-done
		}
	}
}

func (s *Server) runLinear(ctx context.Context) {
	s.runPoller(ctx, func() *sources.Poller { return s.state().linear }, s.linearChanged)
}

// runBoards takes work from each organization's Azure Boards, which change
// only with a restart, as azure_devops does.
func (s *Server) runBoards(ctx context.Context) {
	var wg sync.WaitGroup
	for _, poller := range s.boards {
		wg.Go(func() { s.runPoller(ctx, func() *sources.Poller { return poller }, nil) })
	}
	wg.Wait()
}

func (s *Server) runGitHubIssues(ctx context.Context) {
	s.runPoller(ctx, func() *sources.Poller { return s.state().githubIssues }, s.githubIssuesChanged)
}

func New(machinistConfig config.Config, store *tickets.Store, loaded *factory.Factory, version string, log io.Writer) (*Server, error) {
	if machinistConfig.GitHub.Handle == "" {
		return nil, errors.New("github.handle is required")
	}
	if err := validateAuthStartup(machinistConfig); err != nil {
		return nil, err
	}
	if err := loaded.Validate(machinistConfig.Server.EffectiveDefaultPipeline(), machinistConfig.Repositories()); err != nil {
		return nil, err
	}
	app, appKeyHash, err := loadAppWithHash(machinistConfig, loaded)
	if err != nil {
		return nil, err
	}
	userApps, err := loadUserApps(machinistConfig)
	if err != nil {
		return nil, err
	}
	client := ghclient.New()
	secrets, err := loadSecretBox(machinistConfig)
	if err != nil {
		return nil, err
	}
	var githubTokens linkedGitHubToken
	if secrets != nil && store != nil {
		githubTokens = linkedGitHubTokens(store, secrets)
	}
	apps := newGitHubApps(app, userApps, store, githubTokens)
	tokens, identity := wireGitHubApps(client, apps)
	azure := newAzureDevOps(machinistConfig.AzureDevOps, store.UserLogin)
	if azure != nil && store != nil {
		if err := store.AdoptAzureDevOpsOrganization(context.Background(), azure.settings.Organization); err != nil {
			return nil, fmt.Errorf("file linked Azure DevOps tokens under %s: %w", azure.settings.Organization, err)
		}
	}
	if azure != nil && secrets != nil {
		azure.linked = linkedAzureTokens(store, secrets)
	}
	tokens, identity = runTokens(tokens, azure), runIdentities(identity, azure)
	forges := newForges(client, azure)
	oauthHTTPClient := &http.Client{Timeout: 10 * time.Second}
	attempts, resets := newPasswordLimiters(time.Now)
	mcp := newMCPAccounts(store, secrets, oauthHTTPClient)
	var mcpTokens engine.MCPTokenSource
	if mcp != nil {
		mcpTokens = mcp.tokens
	}
	var notifier engine.Notifier
	if machinistConfig.Notify.Webhook != "" {
		notifier = engine.NewWebhookNotifier(machinistConfig.Notify.Webhook, machinistConfig.Server.PublicURL, log)
	}
	intake := &sources.Intake{
		Client:        client,
		Store:         store,
		DefaultPreset: machinistConfig.Server.EffectiveDefaultPipeline(),
		Repositories:  machinistConfig.Repositories(),
		Presets:       loaded.Preset,
	}
	ticketEngine := engine.New(engine.Options{
		Store:          store,
		Factory:        loaded,
		RunTimeout:     machinistConfig.Server.RunDeadline(),
		Handle:         machinistConfig.GitHub.Handle,
		AutoMerge:      machinistConfig.GitHub.AutoMerges(),
		StewardRetries: machinistConfig.GitHub.StewardRetryLimit(),
		FindPR:         forges.FindPR,
		PullRequests: func(repository string, number int) ship.PullRequestHost {
			return pullRequest{forge: forges, repository: repository, number: number}
		},
		Reviews: humanReviews(forges),
		Post:    forges.Comment,
		Notify:  notifier,
		Trigger: func(ctx context.Context, req engine.TriggerRequest) (tickets.Ticket, bool, error) {
			tk, created, err := intake.Trigger(ctx, sources.TriggerRequest{
				Key:            req.Key,
				Preset:         req.Preset,
				Repo:           req.Repo,
				Prompt:         req.Prompt,
				Vars:           req.Vars,
				ParentTicketID: req.ParentTicketID,
				MergeSHA:       req.MergeSHA,
				SourceURL:      req.SourceURL,
				By:             req.By,
			})
			if errors.Is(err, sources.ErrInvalidRequest) {
				return tk, created, fmt.Errorf("%w: %w", engine.ErrPermanentTrigger, err)
			}
			return tk, created, err
		},
		PublicURL:   machinistConfig.Server.PublicURL,
		GitHubToken: tokens,
		Identity:    identity,
		MCPTokens:   mcpTokens,
		Log:         log,
	})
	linear, err := linearPoller(context.Background(), machinistConfig, loaded, intake, store, log)
	if err != nil {
		return nil, err
	}
	ghIssues, err := githubIssuesPoller(machinistConfig, loaded, app, intake, store, log)
	if err != nil {
		return nil, err
	}
	boards, err := azureBoardsPollers(context.Background(), machinistConfig, loaded, intake, store, azure, log)
	if err != nil {
		return nil, err
	}
	schedule := sources.NewSchedule(store, loaded.Automations, log)
	schedule.Intake = intake
	server := &Server{
		boards:              boards,
		linear:              linear,
		linearChanged:       make(chan struct{}, 1),
		githubIssues:        ghIssues,
		githubIssuesChanged: make(chan struct{}, 1),
		now:                 time.Now,
		config:              machinistConfig,
		store:               store,
		engine:              ticketEngine,
		client:              client,
		azure:               azure,
		intake:              intake,
		schedule:            schedule,
		version:             version,
		presets:             presetViews(loaded),
		factory:             loaded,
		appKeyHash:          appKeyHash,
		userApps:            userApps,
		githubApps:          apps,
		log:                 log,
		csrf:                http.NewCrossOriginProtection(),
		authLimiter:         newIPRateLimiter(authRateLimitMaxEntries, authRateLimitPerSec, authRateLimitBurst, time.Now),
		passwordAttempts:    attempts,
		passwordResets:      resets,
		twoFactorAttempts:   newTwoFactorLimiter(time.Now),
		auditLog:            newAuditLogger(log),
		githubOAuthBase:     defaultGitHubOAuthBase,
		githubAPIBase:       defaultGitHubAPIBase,
		microsoftLoginBase:  defaultMicrosoftLoginBase,
		oauthHTTPClient:     oauthHTTPClient,
		secrets:             secrets,
		mcp:                 mcp,
		mailer:              newMailer(machinistConfig.Email),
		githubSem:           make(chan struct{}, maxConcurrentGitHubLookups),
	}
	if app != nil {
		server.app = app
	}
	ticketEngine.CanAct = server.canAct
	if mcp != nil {
		mcp.factory = func() *factory.Factory { return server.state().factory }
	}
	if log != nil {
		if config.IsPostgresURL(machinistConfig.Server.Database) {
			fmt.Fprintf(log, "machinist: storage backend: postgres (%s)\n", config.RedactDatabaseURL(machinistConfig.Server.Database))
		} else if machinistConfig.Server.Database != "" {
			fmt.Fprintf(log, "machinist: storage backend: sqlite (%s)\n", machinistConfig.Server.Database)
		}
	}
	if store != nil {
		revision, err := store.FactoryRevision(context.Background())
		if err != nil {
			return nil, fmt.Errorf("read the pipelines' revision: %w", err)
		}
		server.factoryRevision = revision
	}
	if store != nil && publicAuthActive(machinistConfig) {
		if hasLegacy, err := store.HasActiveRoleAllToken(context.Background()); err == nil && hasLegacy {
			fmt.Fprintf(log, "machinist: warning: active legacy role-less token(s) exist and will be rejected on this public deployment; replace them with typed operator or --runner tokens\n")
		}
	}
	return server, nil
}

// validateAuthStartup enforces fail-closed public deployment guardrails:
//   - Non-loopback server.public_url requires people to sign in with GitHub,
//     Microsoft or a password unless auth.allow_token_only_public: true is
//     explicitly set.
//   - Any of those requires server.public_url, and GitHub and Microsoft their
//     OAuth env secrets.
func validateAuthStartup(cfg config.Config) error {
	if svc := strings.TrimSpace(os.Getenv("K_SERVICE")); svc != "" {
		if !config.IsPostgresURL(cfg.Server.Database) {
			return fmt.Errorf("refusing to start on Cloud Run (K_SERVICE=%q) with SQLite database; set %s to a PostgreSQL connection URL", svc, config.DatabaseURLEnv)
		}
		if cfg.Server.PublicURL == "" && !cfg.Auth.AllowTokenOnlyPublic {
			return fmt.Errorf("refusing to start on Cloud Run (K_SERVICE=%q) without server.public_url (set server.public_url or auth.allow_token_only_public: true)", svc)
		}
	}
	if isPublicNonLoopback(cfg.Server.PublicURL) && !cfg.Auth.PeopleSignIn() && !cfg.Auth.AllowTokenOnlyPublic {
		return fmt.Errorf("refusing to start on non-loopback server.public_url %q without auth.github.enabled, auth.microsoft.enabled or auth.password.enabled set to true (set auth.allow_token_only_public: true only if you intentionally want token-only public auth)", cfg.Server.PublicURL)
	}
	if cfg.Auth.PeopleSignIn() {
		if cfg.Server.PublicURL == "" {
			return errors.New("server.public_url is required when people sign in with GitHub, Microsoft or a password")
		}
		if err := cfg.Auth.CheckCredentials(); err != nil {
			return err
		}
	}
	return nil
}

// linearPoller checks the Linear section against the factory and the
// connected repositories, so a mistake stops startup instead of dropping work.
// A connected repository is one in github.repositories or one added in
// Settings → Repositories.
func linearPoller(ctx context.Context, machinistConfig config.Config, loaded *factory.Factory, intake *sources.Intake, store *tickets.Store, log io.Writer) (*sources.Poller, error) {
	linear := machinistConfig.Linear
	if !linear.Enabled() {
		return nil, nil
	}
	if err := linear.CheckCredentials(); err != nil {
		return nil, err
	}
	preset := linear.EffectivePipeline()
	if preset == "" {
		preset = machinistConfig.Server.EffectiveDefaultPipeline()
	}
	loadedPreset, ok := loaded.Preset(preset)
	if !ok {
		return nil, fmt.Errorf("linear.pipeline %q is not in the factory", preset)
	}
	if required := loadedPreset.RequiredInputs(); len(required) > 0 {
		return nil, fmt.Errorf("linear.pipeline %q declares required inputs (%s) and cannot be used with Linear", preset, strings.Join(required, ", "))
	}
	connected, err := intake.Connected(ctx)
	if err != nil {
		return nil, fmt.Errorf("list connected repositories: %w", err)
	}
	for _, mapping := range []struct {
		key   string
		repos map[string]string
	}{{"projects", linear.Projects}, {"teams", linear.Teams}} {
		names := slices.Sorted(maps.Keys(mapping.repos))
		for _, name := range names {
			repository := mapping.repos[name]
			if !slices.ContainsFunc(connected, func(listed string) bool { return strings.EqualFold(listed, repository) }) {
				return nil, fmt.Errorf("linear.%s.%s: %s is not a connected repository; add it to github.repositories or in Settings → Repositories", mapping.key, name, repository)
			}
		}
	}
	tracker := &sources.Linear{Token: linear.Token, AppUserID: linear.AppUserID}
	if linear.UsesClientCredentials() {
		// The first poll, at startup, fetches the token.
		tracker.Credentials = &sources.LinearCredentials{ClientID: linear.ClientID, ClientSecret: linear.ClientSecret}
	}
	return &sources.Poller{
		Tracker:        tracker,
		Rules:          sources.TrackerRules{AllowedUsers: linear.AllowedUsers, Preset: preset, Projects: linear.Projects, Teams: linear.Teams},
		Intake:         intake,
		Store:          store,
		Interval:       linear.Poll,
		MaxJobsPerHour: linear.MaxJobsPerHour,
		PublicURL:      machinistConfig.Server.PublicURL,
		Log:            log,
	}, nil
}

// githubIssuesPoller validates the github_issues section against the factory,
// and builds a sources.Poller backed by either the GitHub App installation
// token or GH_TOKEN. It watches the connected GitHub repositories, those in
// config.yaml and those added in the web app, or github_issues.repositories
// of them.
func githubIssuesPoller(machinistConfig config.Config, loaded *factory.Factory, app *githubapp.App, intake *sources.Intake, store *tickets.Store, log io.Writer) (*sources.Poller, error) {
	ghIssues := machinistConfig.GitHubIssues
	if !ghIssues.Enabled() {
		return nil, nil
	}
	token := ghIssues.Token
	if app == nil && token == "" {
		token = strings.TrimSpace(os.Getenv(config.GitHubTokenEnv))
		if token == "" {
			token = strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
		}
	}
	if app == nil && token == "" {
		return nil, fmt.Errorf("github_issues: configure github.app or set %s in the environment", config.GitHubTokenEnv)
	}
	preset := ghIssues.EffectivePipeline()
	if preset == "" {
		preset = machinistConfig.Server.EffectiveDefaultPipeline()
	}
	loadedPreset, ok := loaded.Preset(preset)
	if !ok {
		return nil, fmt.Errorf("github_issues.pipeline %q is not in the factory", preset)
	}
	if required := loadedPreset.RequiredInputs(); len(required) > 0 {
		return nil, fmt.Errorf("github_issues.pipeline %q declares required inputs (%s) and cannot be used with GitHub Issues", preset, strings.Join(required, ", "))
	}
	only := slices.Clone(ghIssues.Repositories)
	tracker := &sources.GitHubIssues{
		Token:           token,
		Label:           ghIssues.EffectiveLabel(),
		InProgressLabel: ghIssues.InProgressLabel,
	}
	if app != nil {
		tracker.TokenFor = app.CachedToken
		tracker.Token = ""
	}
	poller := &sources.Poller{
		Tracker: tracker,
		Rules: sources.TrackerRules{
			AllowedUsers:         slices.Clone(ghIssues.AllowedUsers),
			CaseInsensitiveUsers: true,
			Preset:               preset,
		},
		Intake:         intake,
		Store:          store,
		Interval:       ghIssues.PollInterval(),
		MaxJobsPerHour: ghIssues.EffectiveMaxJobsPerHour(),
		PublicURL:      machinistConfig.Server.PublicURL,
		Log:            log,
	}
	// The watched repositories are read at each poll, from the poller's
	// intake as it stands then, so one connected or removed in the web app
	// is followed without a restart.
	watched := func(ctx context.Context) ([]string, error) {
		return poller.Intake.WatchedGitHub(ctx, only)
	}
	tracker.Watch = watched
	poller.Repositories = watched
	return poller, nil
}

// loadApp loads the GitHub App, when one is configured. Its tokens last an
// hour. A local runner asks for a new one before each step, so no step may be
// allowed longer than that; the run as a whole may be. A Kubernetes run keeps
// the token it started with, and its connector refuses a run longer than one
// token.
func loadApp(machinistConfig config.Config, loaded *factory.Factory) (*githubapp.App, error) {
	if err := checkTokenLifetime(machinistConfig, loaded); err != nil {
		return nil, err
	}
	settings := machinistConfig.GitHub.App
	if settings == nil {
		return nil, nil
	}
	return githubapp.Load(settings.ID, settings.PrivateKeyFile)
}

// wireGitHubApps points the control plane's GitHub client at apps, and
// returns what the engine needs of them. Without apps, the client and runners
// use their own GH_TOKEN.
func wireGitHubApps(client *ghclient.Client, apps *githubApps) (engine.TokenMinter, engine.IdentityFinder) {
	if apps == nil {
		client.WithToken(nil)
		return nil, nil
	}
	client.WithToken(apps.cachedToken)
	return apps.token, apps.identity
}

// stepsFitInAToken reports the first step of a preset that could run longer
// than a GitHub App token lasts. A step runs for its own timeout or, without
// one, for the rest of the run: the preset's timeout, else run_timeout.
func stepsFitInAToken(name string, preset factory.Preset, runDeadline time.Duration) error {
	run, source, fix := preset.Timeout, "the pipeline's timeout", "set the pipeline's timeout"
	if run == 0 {
		run, source, fix = runDeadline, "run_timeout", "set run_timeout"
	}
	for _, step := range runner.Flatten(preset.Steps) {
		if step.Gate != nil || step.Trigger != nil || len(step.Body()) > 0 {
			continue
		}
		limit, from, change := run, source, fix+" or the step's timeout"
		if own := time.Duration(step.TimeoutMillis) * time.Millisecond; own > 0 && own < run {
			limit, from, change = own, "its own timeout", "set its timeout"
		}
		if limit > githubapp.TokenLifetime {
			return fmt.Errorf("pipeline %q step %q may run %s (%s), but GitHub App tokens last %s; %s to %s or less", name, step.Name, limit, from, githubapp.TokenLifetime, change, githubapp.TokenLifetime)
		}
	}
	return nil
}

// pullRequest is one pull request the engine watches until its checks pass.
type pullRequest struct {
	forge      forge.Forge
	repository string
	number     int
}

func (p pullRequest) PullRequest(ctx context.Context) (ship.PullRequest, error) {
	return p.forge.PullRequest(ctx, p.repository, p.number)
}

func (p pullRequest) Checks(ctx context.Context) ([]ship.Check, error) {
	return p.forge.Checks(ctx, p.repository, p.number)
}

func (p pullRequest) Merge(ctx context.Context, head string) (string, error) {
	return p.forge.Merge(ctx, p.repository, p.number, head)
}

func (p pullRequest) UpdateBranch(ctx context.Context) error {
	return p.forge.UpdateBranch(ctx, p.repository, p.number)
}

// SetPRInterval changes how often open pull requests are checked. Tests use it.
func (s *Server) SetPRInterval(interval time.Duration) {
	s.engine.PRInterval = interval
}

// humanReviews counts the reviews people submitted on a pull request up to
// until (when non-zero). Bots' reviews and post-merge reviews are left out.
func humanReviews(host reviewLister) engine.ReviewReader {
	return func(ctx context.Context, repository string, number int, until time.Time) (tickets.Reviews, error) {
		found, err := host.Reviews(ctx, repository, number)
		if err != nil {
			return tickets.Reviews{}, err
		}
		return countHumanReviews(found, until), nil
	}
}

// reviewLister lists a pull request's reviews, as a forge.Forge does.
type reviewLister interface {
	Reviews(ctx context.Context, repository string, number int) ([]forge.Review, error)
}

func countHumanReviews(found []forge.Review, until time.Time) tickets.Reviews {
	var reviews tickets.Reviews
	for _, review := range found {
		if review.Bot {
			continue
		}
		if !until.IsZero() && review.SubmittedAt.After(until) {
			continue
		}
		if reviews.First == nil || review.SubmittedAt.Before(*reviews.First) {
			at := review.SubmittedAt
			reviews.First = &at
		}
		reviews.Count++
	}
	return reviews
}

// SetPollInterval changes how often schedules are checked. Tests use it.
func (s *Server) SetPollInterval(interval time.Duration) {
	s.schedule.Interval = interval
}

// Handler returns the routes of the control plane.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /api/v1/auth/status", s.authStatus)
	mux.HandleFunc("GET /auth/github/start", s.githubOAuthStart)
	mux.HandleFunc("GET /auth/github/callback", s.githubOAuthCallback)
	mux.HandleFunc("GET /auth/microsoft/start", s.microsoftOAuthStart)
	mux.HandleFunc("GET /auth/microsoft/callback", s.microsoftOAuthCallback)
	mux.HandleFunc("GET /auth/mcp/{name}/start", s.mcpOAuthStart)
	mux.HandleFunc("GET /auth/mcp/callback", s.mcpOAuthCallback)
	mux.HandleFunc("POST /api/v1/invites/prepare", s.prepareInvite)
	mux.HandleFunc("POST /api/v1/invites/accept-password", s.acceptInviteWithPassword)
	mux.HandleFunc("POST /api/v1/auth/password", s.passwordSignIn)
	mux.HandleFunc("POST /api/v1/auth/password/forgot", s.forgotPassword)
	mux.HandleFunc("POST /api/v1/auth/password/reset/check", s.checkPasswordReset)
	mux.HandleFunc("POST /api/v1/auth/password/reset", s.resetPassword)
	mux.HandleFunc("POST /api/v1/auth/two-factor", s.verifySignInCode)
	mux.HandleFunc("/mcp", s.handleMCP)
	mux.HandleFunc("POST /api/v1/session", s.signIn)
	mux.HandleFunc("DELETE /api/v1/session", s.requireSignedIn(s.signOut))
	mux.HandleFunc("GET /api/v1/me", s.requireSignedIn(s.getMe))
	mux.HandleFunc("GET /api/v1/me/sessions", s.requireScope(tickets.ScopeRead, s.listMySessions))
	mux.HandleFunc("DELETE /api/v1/me/sessions/{id}", s.requireScope(tickets.ScopeRead, s.revokeMySession))
	mux.HandleFunc("GET /api/v1/me/linked-accounts", s.requireScope(tickets.ScopeRead, s.listLinkedAccounts))
	mux.HandleFunc("POST /api/v1/me/linked-accounts/azure-devops", s.requireScope(tickets.ScopeRead, s.linkAzureDevOps))
	mux.HandleFunc("POST /api/v1/me/linked-accounts/github", s.requireScope(tickets.ScopeRead, s.linkGitHubToken))
	mux.HandleFunc("PUT /api/v1/me/password", s.requireScope(tickets.ScopeRead, s.setMyPassword))
	mux.HandleFunc("GET /api/v1/me/two-factor", s.requireSignedIn(s.getMyTwoFactor))
	mux.HandleFunc("POST /api/v1/me/two-factor/setup", s.requireSignedIn(s.setUpMyTwoFactor))
	mux.HandleFunc("POST /api/v1/me/two-factor/enable", s.requireSignedIn(s.enableMyTwoFactor))
	mux.HandleFunc("POST /api/v1/me/two-factor/disable", s.requireSignedIn(s.disableMyTwoFactor))
	mux.HandleFunc("POST /api/v1/me/two-factor/recovery-codes", s.requireScope(tickets.ScopeRead, s.renewMyRecoveryCodes))
	mux.HandleFunc("DELETE /api/v1/me/linked-accounts/{provider}", s.requireScope(tickets.ScopeRead, s.unlinkAccount))
	mux.HandleFunc("POST /api/v1/tickets", s.requireScope(tickets.ScopeRun, s.createTicket))
	mux.HandleFunc("GET /api/v1/tickets", s.requireScope(tickets.ScopeRead, s.listTickets))
	mux.HandleFunc("GET /api/v1/tickets/{id}", s.requireScope(tickets.ScopeRead, s.teamJob(s.getTicket)))
	mux.HandleFunc("DELETE /api/v1/tickets/{id}", s.requireToken(s.teamJob(s.deleteTicket)))
	mux.HandleFunc("POST /api/v1/tickets/{id}/cancel", s.requireScope(tickets.ScopeRun, s.teamJob(s.cancelTicket)))
	mux.HandleFunc("POST /api/v1/tickets/{id}/pause", s.requireScope(tickets.ScopeRun, s.teamJob(s.pauseTicket)))
	mux.HandleFunc("POST /api/v1/tickets/{id}/resume", s.requireScope(tickets.ScopeRun, s.teamJob(s.resumeTicket)))
	mux.HandleFunc("POST /api/v1/tickets/{id}/rerun", s.requireScope(tickets.ScopeRun, s.teamJob(s.rerunTicket)))
	mux.HandleFunc("PUT /api/v1/tickets/{id}/waits-on", s.requireScope(tickets.ScopeRun, s.teamJob(s.setTicketWaitsOn)))
	mux.HandleFunc("POST /api/v1/tickets/{id}/approve", s.requireScope(tickets.ScopeRun, s.teamJob(s.approveTicket)))
	mux.HandleFunc("POST /api/v1/tickets/{id}/deny", s.requireScope(tickets.ScopeRun, s.teamJob(s.denyTicket)))
	mux.HandleFunc("GET /api/v1/runs/{id}/events", s.requireScope(tickets.ScopeRead, s.teamRun(s.runEvents)))
	mux.HandleFunc("GET /api/v1/runs/{id}/patch", s.requireScope(tickets.ScopeRead, s.teamRun(s.runPatch)))
	mux.HandleFunc("GET /api/v1/ledger", s.requireScope(tickets.ScopeRead, s.ledger))
	mux.HandleFunc("GET /api/v1/usage", s.requireScope(tickets.ScopeRead, s.usage))
	mux.HandleFunc("GET /api/v1/stats", s.requireScope(tickets.ScopeRead, s.stats))
	mux.HandleFunc("POST /machinist/run", s.requireScope(tickets.ScopeRun, s.runJob))
	mux.HandleFunc("GET /machinist/jobs", s.requireScope(tickets.ScopeRead, s.listJobs))
	mux.HandleFunc("GET /machinist/jobs/{id}", s.requireScope(tickets.ScopeRead, s.teamJob(s.getJob)))
	mux.HandleFunc("DELETE /machinist/jobs/{id}", s.requireToken(s.teamJob(s.deleteJob)))
	mux.HandleFunc("POST /machinist/jobs/{id}/cancel", s.requireScope(tickets.ScopeRun, s.teamJob(s.cancelJob)))
	mux.HandleFunc("POST /machinist/jobs/{id}/pause", s.requireScope(tickets.ScopeRun, s.teamJob(s.pauseRunJob)))
	mux.HandleFunc("POST /machinist/jobs/{id}/resume", s.requireScope(tickets.ScopeRun, s.teamJob(s.resumeRunJob)))
	mux.HandleFunc("POST /machinist/jobs/{id}/rerun", s.requireScope(tickets.ScopeRun, s.teamJob(s.rerunJob)))
	mux.HandleFunc("PUT /machinist/jobs/{id}/waits-on", s.requireScope(tickets.ScopeRun, s.teamJob(s.setJobWaitsOn)))
	mux.HandleFunc("POST /machinist/jobs/{id}/approve", s.requireScope(tickets.ScopeRun, s.teamJob(s.approveJob)))
	mux.HandleFunc("POST /machinist/jobs/{id}/deny", s.requireScope(tickets.ScopeRun, s.teamJob(s.denyJob)))
	mux.HandleFunc("POST /api/v1/runners/poll", s.requireRunner(s.poll))
	mux.HandleFunc("POST /api/v1/runners/stopped", s.requireRunner(s.runnerStopped))
	mux.HandleFunc("POST /api/v1/runners/mcp-discovery", s.requireRunner(s.pollMCPDiscovery))
	mux.HandleFunc("POST /api/v1/runners/mcp-discovery/result", s.requireRunner(s.finishMCPDiscovery))
	mux.HandleFunc("GET /api/v1/runners", s.requireScope(tickets.ScopeRead, s.listRunners))
	mux.HandleFunc("GET /api/v1/runners/sample", s.requireScope(tickets.ScopeRead, s.getRunnerSample))
	mux.HandleFunc("GET /api/v1/runners/sample.zip", s.requireScope(tickets.ScopeRead, s.downloadRunnerSample))
	mux.HandleFunc("DELETE /api/v1/runners/{name}", s.requireToken(s.removeRunner))
	mux.HandleFunc("GET /api/v1/me/runners", s.requireScope(tickets.ScopeRun, s.listMyRunners))
	mux.HandleFunc("POST /api/v1/me/runners", s.requireScope(tickets.ScopeRun, s.createMyRunner))
	mux.HandleFunc("PATCH /api/v1/me/runners/{name}", s.requireScope(tickets.ScopeRun, s.updateMyRunner))
	mux.HandleFunc("DELETE /api/v1/me/runners/{name}", s.requireScope(tickets.ScopeRun, s.removeMyRunner))
	mux.HandleFunc("POST /api/v1/runs/{id}/heartbeat", s.requireRunner(s.heartbeat))
	mux.HandleFunc("POST /api/v1/runs/{id}/events", s.requireRunner(s.ingestEvents))
	mux.HandleFunc("POST /api/v1/runs/{id}/complete", s.requireRunner(s.complete))
	mux.HandleFunc("POST /api/v1/runs/{id}/github-token", s.requireRunner(s.runToken))
	mux.HandleFunc("POST /api/v1/runs/{id}/mcp-tokens", s.requireRunner(s.runMCPTokens))
	mux.HandleFunc("GET /api/v1/repositories", s.requireScope(tickets.ScopeRead, s.listRepositories))
	mux.HandleFunc("GET /api/v1/setup", s.requireToken(s.getSetup))
	mux.HandleFunc("POST /api/v1/repositories", s.requireToken(s.addRepository))
	mux.HandleFunc("DELETE /api/v1/repositories/{repo...}", s.requireToken(s.removeRepository))
	mux.HandleFunc("GET /api/v1/projects", s.requireScope(tickets.ScopeRead, s.listProjects))
	mux.HandleFunc("POST /api/v1/projects", s.requireScope(tickets.ScopeRun, s.createProject))
	mux.HandleFunc("GET /api/v1/projects/{id}", s.requireScope(tickets.ScopeRead, s.getProject))
	mux.HandleFunc("PATCH /api/v1/projects/{id}", s.requireScope(tickets.ScopeRun, s.updateProject))
	mux.HandleFunc("DELETE /api/v1/projects/{id}", s.requireToken(s.deleteProject))
	mux.HandleFunc("GET /api/v1/pipelines", s.requireScope(tickets.ScopeRead, s.listPresets))
	mux.HandleFunc("GET /api/v1/presets", s.requireScope(tickets.ScopeRead, s.listPresets))
	mux.HandleFunc("POST /api/v1/pipelines/dry-run", s.requireScope(tickets.ScopeRead, s.dryRunPipeline))
	mux.HandleFunc("POST /api/v1/pipelines", s.requireToken(s.createPipeline))
	mux.HandleFunc("PUT /api/v1/pipelines/{name}", s.requireToken(s.updatePipeline))
	mux.HandleFunc("GET /api/v1/pipelines/{name}/versions", s.requireScope(tickets.ScopeRead, s.listPipelineVersions))
	mux.HandleFunc("GET /api/v1/pipelines/{name}/versions/{version}", s.requireScope(tickets.ScopeRead, s.getPipelineVersion))
	mux.HandleFunc("DELETE /api/v1/pipelines/{name}", s.requireToken(s.deletePipeline))
	mux.HandleFunc("PUT /api/v1/settings/default-pipeline", s.requireToken(s.setDefaultPipeline))
	mux.HandleFunc("GET /api/v1/recipes", s.requireScope(tickets.ScopeRead, s.listRecipes))
	mux.HandleFunc("GET /api/v1/blocks", s.requireScope(tickets.ScopeRead, s.listBlocks))
	mux.HandleFunc("POST /api/v1/blocks", s.requireToken(s.createBlock))
	mux.HandleFunc("PUT /api/v1/blocks/{name}", s.requireToken(s.updateBlock))
	mux.HandleFunc("DELETE /api/v1/blocks/{name}", s.requireToken(s.deleteBlock))
	mux.HandleFunc("GET /api/v1/agents", s.requireScope(tickets.ScopeRead, s.listAgents))
	mux.HandleFunc("POST /api/v1/agents", s.requireToken(s.createAgent))
	mux.HandleFunc("PUT /api/v1/agents/{name}", s.requireToken(s.updateAgent))
	mux.HandleFunc("DELETE /api/v1/agents/{name}", s.requireToken(s.deleteAgent))
	mux.HandleFunc("GET /api/v1/factory-files", s.requireScope(tickets.ScopeRead, s.listFactoryFiles))
	mux.HandleFunc("POST /api/v1/factory-files", s.requireToken(s.createFactoryFile))
	mux.HandleFunc("PUT /api/v1/factory-files/{path...}", s.requireToken(s.updateFactoryFile))
	mux.HandleFunc("DELETE /api/v1/factory-files/{path...}", s.requireToken(s.deleteFactoryFile))
	mux.HandleFunc("POST /api/v1/mcp-servers/{name}/discover", s.requireToken(s.discoverMCPTools))
	mux.HandleFunc("GET /api/v1/mcp-accounts", s.requireScope(tickets.ScopeRead, s.listMCPAccounts))
	mux.HandleFunc("DELETE /api/v1/mcp-accounts/{name}/{account}", s.requireScope(tickets.ScopeRead, s.disconnectMCPAccount))
	mux.HandleFunc("GET /api/v1/settings/github", s.requireToken(s.githubSettings))
	mux.HandleFunc("GET /api/v1/settings/linear", s.requireToken(s.linearSettings))
	mux.HandleFunc("GET /api/v1/settings/email", s.requireToken(s.emailSettings))
	mux.HandleFunc("PUT /api/v1/settings/email", s.requireToken(s.saveEmailSettings))
	mux.HandleFunc("DELETE /api/v1/settings/email", s.requireToken(s.deleteEmailSettings))
	mux.HandleFunc("POST /api/v1/settings/email/test", s.requireToken(s.testEmail))
	mux.HandleFunc("GET /api/v1/tokens", s.requireToken(s.listTokens))
	mux.HandleFunc("POST /api/v1/tokens", s.requireToken(s.createToken))
	mux.HandleFunc("POST /api/v1/tokens/{name}/regenerate", s.requireToken(s.regenerateToken))
	mux.HandleFunc("DELETE /api/v1/tokens/{name}", s.requireToken(s.revokeToken))
	mux.HandleFunc("GET /api/v1/team/members", s.requireToken(s.listTeamMembers))
	mux.HandleFunc("PATCH /api/v1/team/members/{id}", s.requireToken(s.updateTeamMember))
	mux.HandleFunc("DELETE /api/v1/team/members/{id}/two-factor", s.requireToken(s.resetMemberTwoFactor))
	mux.HandleFunc("GET /api/v1/team/two-factor", s.requireToken(s.getTwoFactorRule))
	mux.HandleFunc("PUT /api/v1/team/two-factor", s.requireToken(s.setTwoFactorRule))
	mux.HandleFunc("GET /api/v1/team/invites", s.requireToken(s.listTeamInvites))
	mux.HandleFunc("POST /api/v1/team/invites", s.requireToken(s.createTeamInvite))
	mux.HandleFunc("POST /api/v1/team/invites/{id}/regenerate", s.requireToken(s.regenerateTeamInvite))
	mux.HandleFunc("DELETE /api/v1/team/invites/{id}", s.requireToken(s.revokeTeamInvite))
	mux.HandleFunc("GET /api/v1/me/teams", s.requireScope(tickets.ScopeRead, s.listMyTeams))
	mux.HandleFunc("GET /api/v1/teams", s.requireToken(s.listTeams))
	mux.HandleFunc("PUT /api/v1/settings/teams", s.requireToken(s.setTeamsEnabled))
	mux.HandleFunc("POST /api/v1/teams", s.requireToken(s.createTeam))
	mux.HandleFunc("PATCH /api/v1/teams/{id}", s.requireToken(s.updateTeam))
	mux.HandleFunc("DELETE /api/v1/teams/{id}", s.requireToken(s.deleteTeam))
	mux.HandleFunc("POST /api/v1/teams/{id}/members", s.requireToken(s.addTeamMember))
	mux.HandleFunc("DELETE /api/v1/teams/{id}/members/{user}", s.requireToken(s.removeTeamMember))
	mux.HandleFunc("GET /api/v1/automations", s.requireScope(tickets.ScopeRead, s.listAutomations))
	mux.HandleFunc("POST /api/v1/automations", s.requireScope(tickets.ScopeRun, s.createAutomation))
	mux.HandleFunc("PUT /api/v1/automations/{name}", s.requireScope(tickets.ScopeRun, s.updateAutomation))
	mux.HandleFunc("DELETE /api/v1/automations/{name}", s.requireScope(tickets.ScopeRun, s.deleteAutomation))
	mux.HandleFunc("POST /api/v1/automations/{name}/run", s.requireScope(tickets.ScopeRun, s.runAutomation))
	mux.HandleFunc("POST /api/v1/reload", s.requireToken(s.reload))
	mux.Handle("/", http.FileServer(http.FS(mustSub(webAssets, "web/dist"))))
	var handler http.Handler = s.csrfMiddleware(mux)
	cfg := s.state().config
	loopback := isLoopbackListen(cfg.Server.Listen)
	if cfg.Server.PublicURL != "" {
		handler = canonicalHostOnly(cfg.Server.PublicURL, handler)
	}
	if loopback {
		handler = loopbackHostOnly(publicURLHost(cfg.Server.PublicURL), handler)
	}
	return s.securityHeaders(handler)
}

func mustSub(files fs.FS, directory string) fs.FS {
	sub, err := fs.Sub(files, directory)
	if err != nil {
		panic(err)
	}
	return sub
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' blob: https://avatars.githubusercontent.com; font-src 'self'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		if isHTTPS(s.state().config, r) {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	if isPublicNonLoopback(s.state().config.Server.PublicURL) {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"version": s.version})
}

// Serve runs the API and the engine until ctx ends.
func (s *Server) Serve(ctx context.Context, onListening func(net.Addr)) error {
	cfg := s.state().config
	listener, err := net.Listen("tcp", cfg.Server.Listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Server.Listen, err)
	}
	defer listener.Close()
	if onListening != nil {
		onListening(listener.Addr())
	}
	httpServer := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: httpReadHeaderTimeout,
		ReadTimeout:       httpReadTimeout,
		WriteTimeout:      httpWriteTimeout,
		IdleTimeout:       httpIdleTimeout,
	}
	served := make(chan error, 1)
	go func() {
		if cfg.Server.TLSCert != "" {
			served <- httpServer.ServeTLS(listener, cfg.Server.TLSCert, cfg.Server.TLSKey)
			return
		}
		served <- httpServer.Serve(listener)
	}()
	bgCtx, stopBG := context.WithCancel(ctx)
	defer stopBG()
	drainCtx, cancelDrain := context.WithCancel(context.Background())
	defer cancelDrain()
	bgDone := make(chan struct{})
	go func() {
		defer close(bgDone)
		s.runLeaderSupervisorWithDrain(bgCtx, drainCtx)
	}()
	// Every control plane, leader or not, follows changes to the pipelines.
	go s.watchFactory(bgCtx)

	select {
	case err = <-served:
	case <-ctx.Done():
		// Parallel SIGTERM shutdown (Cloud Run 10s budget): cancel background
		// loops immediately while draining active HTTP requests (6s max).
		stopBG()
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), httpShutdownTimeout)
		defer cancel()
		err = errors.Join(httpServer.Shutdown(shutdown), <-served)
	}
	stopBG()
	drainBudget := s.leaderCfg.drainTimeout
	if drainBudget <= 0 {
		drainBudget = backgroundShutdownTimeout
	}
	drainTimer := time.AfterFunc(drainBudget, cancelDrain)
	defer drainTimer.Stop()
	<-bgDone
	if s.engine != nil {
		webhookBudget := s.webhookShutdownTimeout
		if webhookBudget <= 0 {
			webhookBudget = webhookShutdownTimeout
		}
		webhookCtx, cancelWebhook := context.WithTimeout(context.Background(), webhookBudget)
		if waitErr := s.engine.WaitNotifications(webhookCtx); waitErr != nil && s.log != nil {
			fmt.Fprintf(s.log, "machinist: timed out waiting for in-flight webhook notifications: %v\n", waitErr)
		}
		cancelWebhook()
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *Server) runAuthPrune(ctx context.Context) {
	if s.store == nil {
		return
	}
	_ = s.store.PruneExpiredAuth(ctx)
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = s.store.PruneExpiredAuth(ctx)
		}
	}
}

func (s *Server) pruneRunBlobsOnce(ctx context.Context) {
	if s.store == nil {
		return
	}
	serverCfg := s.state().config.Server
	res, err := s.store.PruneRunBlobs(ctx, tickets.RetentionPolicy{
		BlobTTL:       serverCfg.BlobRetention(),
		CheckpointTTL: serverCfg.CheckpointRetention(),
	})
	if err != nil {
		if ctx.Err() == nil && s.log != nil {
			fmt.Fprintf(s.log, "machinist: retention prune failed: %v\n", err)
		}
		return
	}
	if res.Total() > 0 && s.log != nil {
		fmt.Fprintf(s.log, "machinist: pruned expired run blobs (events=%d patches=%d progress=%d checkpoints=%d)\n",
			res.ActivityEvents, res.Patches, res.Progress, res.Checkpoints)
	}
}

func (s *Server) runRetentionPrune(ctx context.Context) {
	if s.store == nil {
		return
	}
	interval := s.retentionPruneInterval
	if interval <= 0 {
		interval = defaultRetentionPruneInterval
	}
	s.pruneRunBlobsOnce(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.pruneRunBlobsOnce(ctx)
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, limit int64, target any) bool {
	if !hasBearerHeader(r) {
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, errors.New("Content-Type must be application/json"))
			return false
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := json.NewDecoder(r.Body).Decode(target); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return false
	}
	return true
}
