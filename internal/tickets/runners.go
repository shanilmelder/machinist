package tickets

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/protocol"
)

// Runner is one machine or cluster that asks for work, as it last described
// itself, with the runs it holds now.
type Runner struct {
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Harnesses []string `json:"harnesses"`
	Labels    []string `json:"labels"`
	// Probed is true when the runner looked up its harnesses, so a list with
	// no agent harness means it has none, not that it did not say.
	Probed bool `json:"probed"`
	// Images are the patterns of the images the runner lets projects run
	// their jobs in. Only a Docker runner allows any.
	Images []string `json:"images"`
	// Env names the environment variables the runner gives its steps, never
	// their values. Only a runner that lists MCP servers' tools says.
	Env []string `json:"env"`
	// OwnerUserID and OwnerLogin name the person the runner belongs to; both
	// are empty for a shared runner. Shareable is set when a person's runner
	// also takes other people's jobs, and TeamShared when it takes its owner's
	// teams' jobs, run as its owner. See MayClaim.
	OwnerUserID string `json:"owner_user_id,omitempty"`
	OwnerLogin  string `json:"owner_login,omitempty"`
	// OwnerName is the owner's name, or else their email, for people who
	// have no GitHub login.
	OwnerName   string    `json:"owner_name,omitempty"`
	Shareable   bool      `json:"shareable,omitempty"`
	TeamShared  bool      `json:"team_shared,omitempty"`
	Slots       int       `json:"slots"`
	LastContact time.Time `json:"last_contact"`
	// StoppedAt is when the runner said it was shutting down, so it is
	// offline without waiting for its last contact to age. It is cleared the
	// next time the runner makes contact.
	StoppedAt *time.Time  `json:"stopped_at,omitempty"`
	Jobs      []RunnerJob `json:"jobs"`
}

// RunnerJob is one run a runner is doing, with the step it is on and the
// last action that step's agent named.
type RunnerJob struct {
	RunID         string     `json:"run_id"`
	TicketID      string     `json:"ticket_id"`
	Title         string     `json:"title"`
	Kind          string     `json:"kind"`
	Reviewer      string     `json:"reviewer,omitempty"`
	StartedAt     time.Time  `json:"started_at"`
	Step          string     `json:"step,omitempty"`
	StepStartedAt *time.Time `json:"step_started_at,omitempty"`
	Action        string     `json:"action,omitempty"`
	// Preset is the job's preset. The control plane fills in Agents, the
	// agents its current step runs, from the factory.
	Preset  string           `json:"preset"`
	Harness string           `json:"harness,omitempty"`
	Model   string           `json:"model,omitempty"`
	Agents  []protocol.Agent `json:"agents,omitempty"`
	// TeamID is the job's team, which decides who sees it. Hidden is set on a
	// job the caller may not see: it fills a slot, and says only since when.
	TeamID string `json:"-"`
	Hidden bool   `json:"hidden,omitempty"`
}

// Queue is the runs no runner has taken yet.
type Queue struct {
	Waiting int        `json:"waiting"`
	Oldest  *time.Time `json:"oldest_queued_at,omitempty"`
	// Blocked is the waiting runs no online runner can take, because none
	// has the harnesses their agents run. The control plane fills it in.
	Blocked []HarnessWait `json:"blocked,omitempty"`
}

// HarnessWait is how many queued runs wait for a runner with these harnesses
// and/or host labels.
type HarnessWait struct {
	Harnesses []string `json:"harnesses,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	// Images are the images the runs need, from their project and their
	// pipeline, that keep every online runner from taking them.
	Images []string `json:"images,omitempty"`
	// Owner is the GitHub login of a person whose runs wait for their own
	// runner, none of which is online, and OwnerName their name: a person
	// with no GitHub login has only a name. Owner is their ID when Machinist
	// knows neither. Shared is set for runs that wait for
	// a shared or shareable runner: runs no one started, or of people with no
	// runner of their own.
	Owner     string `json:"owner,omitempty"`
	OwnerName string `json:"owner_name,omitempty"`
	Shared    bool   `json:"shared,omitempty"`
	// NoAccounts names the people whose runners, shared with the runs'
	// team, would take them, but whom Machinist has no accounts to run them
	// as on their repository.
	NoAccounts []string `json:"no_accounts,omitempty"`
	Waiting    int      `json:"waiting"`
}

// RecordRunner stores what a runner said about itself when it asked for work:
// images are the patterns of the images it lets projects use.
func (s *Store) RecordRunner(ctx context.Context, name, kind string, harnesses, labels []string, slots int, probed bool, images []string) error {
	if slots < 1 {
		slots = 1
	}
	normalizedLabels, err := config.NormalizeLabels(labels)
	if err != nil {
		return err
	}
	_, err = s.q().ExecContext(ctx, `INSERT INTO runners(name,kind,harnesses,labels,images,slots,last_contact,probed) VALUES(?,?,?,?,?,?,?,?)
  ON CONFLICT(name) DO UPDATE SET kind=excluded.kind,harnesses=excluded.harnesses,labels=excluded.labels,images=excluded.images,slots=excluded.slots,last_contact=excluded.last_contact,probed=excluded.probed,stopped_at=NULL`,
		name, kind, strings.Join(harnesses, ","), strings.Join(normalizedLabels, ","), strings.Join(images, ","), slots, stamp(s.now()), boolToInt(probed))
	return err
}

// TouchRunner notes that a runner made contact. A runner with every slot busy
// stops asking for work, so its heartbeats are what keep it online.
func (s *Store) TouchRunner(ctx context.Context, name string) error {
	_, err := s.q().ExecContext(ctx, `UPDATE runners SET last_contact=?,stopped_at=NULL WHERE name=?`, stamp(s.now()), name)
	return err
}

// StopRunner notes that a runner said it is shutting down, so it shows as
// stopped at once rather than when its last contact ages. It reports
// ErrNotFound for a runner that never asked for work.
func (s *Store) StopRunner(ctx context.Context, name string) error {
	result, err := s.q().ExecContext(ctx, `UPDATE runners SET stopped_at=? WHERE name=?`, stamp(s.now()), name)
	if err != nil {
		return err
	}
	if changed, err := result.RowsAffected(); err == nil && changed == 0 {
		return ErrNotFound
	}
	return nil
}

var (
	// ErrRunnerBusy means a runner still holds running jobs.
	ErrRunnerBusy = errors.New("the runner has running jobs")
	// ErrRunnerOnline means a runner made contact too recently to remove.
	ErrRunnerOnline = errors.New("the runner is online")
)

// RemoveRunner forgets a runner that has not made contact since onlineSince,
// or said it stopped, and holds no running job, such as a machine that was
// taken out of service.
// A runner that asks for work again comes back.
func (s *Store) RemoveRunner(ctx context.Context, name string, onlineSince time.Time) error {
	return s.inTx(ctx, func(tx querier) error {
		var contact, stopped sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT last_contact,stopped_at FROM runners WHERE name=?`+s.forUpdate(), name).Scan(&contact, &stopped); errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if at := parseTime(contact); at != nil && !at.Before(onlineSince) && parseTime(stopped) == nil {
			return ErrRunnerOnline
		}
		var running int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE runner=? AND status=?`, name, RunRunning).Scan(&running); err != nil {
			return err
		}
		if running > 0 {
			return ErrRunnerBusy
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM runners WHERE name=?`, name)
		return err
	})
}

// Fleet returns every runner by name with its running jobs, and the queue.
func (s *Store) Fleet(ctx context.Context) ([]Runner, Queue, error) {
	runners, err := s.listRunners(ctx)
	if err != nil {
		return nil, Queue{}, err
	}
	byName := make(map[string]*Runner, len(runners))
	for index := range runners {
		byName[runners[index].Name] = &runners[index]
	}
	rows, err := s.q().QueryContext(ctx, `SELECT r.runner,r.id,r.ticket_id,t.title,t.agent,COALESCE(t.harness,''),COALESCE(t.model,''),r.kind,r.reviewer,r.started_at,
  COALESCE(p.step,''),p.step_started_at,COALESCE(p.action,''),COALESCE(t.team_id,'')
  FROM runs r JOIN tickets t ON t.id=r.ticket_id LEFT JOIN run_progress p ON p.run=r.id WHERE r.status=? ORDER BY r.started_at`, RunRunning)
	if err != nil {
		return nil, Queue{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var runner string
		var job RunnerJob
		var started, stepStarted sql.NullString
		if err := rows.Scan(&runner, &job.RunID, &job.TicketID, &job.Title, &job.Preset, &job.Harness, &job.Model, &job.Kind, &job.Reviewer, &started, &job.Step, &stepStarted, &job.Action, &job.TeamID); err != nil {
			return nil, Queue{}, err
		}
		job.StepStartedAt = parseTime(stepStarted)
		if at := parseTime(started); at != nil {
			job.StartedAt = *at
		}
		if owner := byName[runner]; owner != nil {
			owner.Jobs = append(owner.Jobs, job)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, Queue{}, err
	}
	var queue Queue
	var oldest sql.NullString
	if err := s.q().QueryRowContext(ctx, `SELECT COUNT(*),MIN(queued_at) FROM runs WHERE status=?`, RunQueued).Scan(&queue.Waiting, &oldest); err != nil {
		return nil, Queue{}, err
	}
	queue.Oldest = parseTime(oldest)
	return runners, queue, nil
}

// QueuedSpec counts queued agent runs sharing a preset, ticket-level
// harness/model/runs_on overrides and project image.
type QueuedSpec struct {
	Preset  string
	Harness string
	Model   string
	RunsOn  []string
	// Image is the image the runs' project names, or empty.
	Image string
	// Owner is the user the runs belong to; empty for no one.
	Owner string
	// Team is the runs' team, or empty, and Repo their repository, which
	// decide whether a teammate's runner can take them.
	Team    string
	Repo    string
	Waiting int
}

// QueuedSpecs counts the agent runs no runner has taken yet by preset,
// ticket-level harness/model/runs_on overrides and project image.
func (s *Store) QueuedSpecs(ctx context.Context) ([]QueuedSpec, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT t.agent,COALESCE(t.harness,''),COALESCE(t.model,''),COALESCE(t.runs_on,''),COALESCE(p.image,''),COALESCE(t.owner_user_id,''),COALESCE(t.team_id,''),t.repo,COUNT(*)
  FROM runs r JOIN tickets t ON t.id=r.ticket_id LEFT JOIN projects p ON p.id=t.project_id
  WHERE r.status=? AND r.kind=?
  GROUP BY t.agent,COALESCE(t.harness,''),COALESCE(t.model,''),COALESCE(t.runs_on,''),COALESCE(p.image,''),COALESCE(t.owner_user_id,''),COALESCE(t.team_id,''),t.repo`, RunQueued, RunKindAgent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	specs := []QueuedSpec{}
	for rows.Next() {
		var spec QueuedSpec
		var runsOn string
		if err := rows.Scan(&spec.Preset, &spec.Harness, &spec.Model, &runsOn, &spec.Image, &spec.Owner, &spec.Team, &spec.Repo, &spec.Waiting); err != nil {
			return nil, err
		}
		spec.RunsOn = splitLabels(runsOn)
		specs = append(specs, spec)
	}
	return specs, rows.Err()
}

func (s *Store) listRunners(ctx context.Context) ([]Runner, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT r.name,r.kind,r.harnesses,COALESCE(r.labels,''),COALESCE(r.images,''),COALESCE(r.env,''),r.slots,r.last_contact,r.stopped_at,r.probed,
  COALESCE(k.owner_user_id,''),COALESCE(k.shareable,0),COALESCE(k.team_shared,0),COALESCE(u.github_login,''),COALESCE(NULLIF(u.name,''),u.email,'')
  FROM runners r
  LEFT JOIN tokens k ON k.name=r.name AND k.revoked_at IS NULL
  LEFT JOIN users u ON u.id=k.owner_user_id
  ORDER BY r.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runners := []Runner{}
	for rows.Next() {
		runner := Runner{Harnesses: []string{}, Labels: []string{}, Images: []string{}, Env: []string{}, Jobs: []RunnerJob{}}
		var harnesses, labels, images, env string
		var contact, stopped sql.NullString
		var probed, shareable, teamShared int
		if err := rows.Scan(&runner.Name, &runner.Kind, &harnesses, &labels, &images, &env, &runner.Slots, &contact, &stopped, &probed, &runner.OwnerUserID, &shareable, &teamShared, &runner.OwnerLogin, &runner.OwnerName); err != nil {
			return nil, err
		}
		runner.Probed = probed != 0
		runner.Shareable = shareable != 0
		runner.TeamShared = teamShared != 0
		if harnesses != "" {
			runner.Harnesses = strings.Split(harnesses, ",")
		}
		if labels != "" {
			runner.Labels = strings.Split(labels, ",")
		}
		if images != "" {
			runner.Images = strings.Split(images, ",")
		}
		if env != "" {
			runner.Env = strings.Split(env, ",")
		}
		if at := parseTime(contact); at != nil {
			runner.LastContact = *at
		}
		runner.StoppedAt = parseTime(stopped)
		runners = append(runners, runner)
	}
	return runners, rows.Err()
}
