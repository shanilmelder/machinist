package tickets

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"
)

// Personal runners. A runner token, and so the runner that uses it, may belong
// to a person, and so may a job. A person's runner works for that person. A
// shareable one also helps people who have no runner of their own. One shared
// with its owner's teams also takes their teammates' jobs when their own
// runners are busy, and runs them as its owner. A runner that belongs to no
// one is shared, as every runner was before.

// RunnerOwner is who a runner belongs to.
type RunnerOwner struct {
	// UserID is empty for a shared runner.
	UserID string
	// Shareable lets a person's runner take the jobs of people who have no
	// runner of their own, and jobs with no person behind them.
	Shareable bool
	// TeamShared lets a person's runner take the jobs of their teams when
	// the job owner's own runners cannot take them now. Such a run uses the
	// runner owner's accounts, never the job owner's.
	TeamShared bool
}

// JobOwner is who a queued job belongs to, as a runner deciding whether to
// take it sees them.
type JobOwner struct {
	// UserID is the job's owner, or empty for no one.
	UserID string
	// TeamID is the job's team, or empty.
	TeamID string
	// HasRunner is whether the owner has a runner of their own, online or
	// not: their jobs then wait for it rather than run on a stranger's.
	HasRunner bool
	// RunnerFree is whether one of the owner's runners is online with a free
	// slot and could take the job now, so a teammate's runner leaves it.
	RunnerFree bool
}

// MayClaim reports whether a runner may take a job, and, when it may, whose
// accounts the run uses: acting is empty for the job owner's, or the runner
// owner's ID when the runner takes a teammate's job. teams are the runner
// owner's teams, which matter only for a runner shared with them.
//
// A job never runs on someone else's machine with its owner's accounts when
// its owner has a machine of their own: it waits for that machine, unless a
// teammate shared theirs, and then it runs as that teammate.
func MayClaim(runner RunnerOwner, teams []string, job JobOwner) (ok bool, acting string) {
	if job.UserID == runner.UserID {
		return true, ""
	}
	if runner.UserID == "" {
		return job.UserID == "" || !job.HasRunner, ""
	}
	if runner.TeamShared && job.TeamID != "" && slices.Contains(teams, job.TeamID) && !job.RunnerFree {
		return true, runner.UserID
	}
	if runner.Shareable && (job.UserID == "" || !job.HasRunner) {
		return true, ""
	}
	return false, ""
}

// RunnerOwnership returns who the runner token called name belongs to.
func (s *Store) RunnerOwnership(ctx context.Context, name string) (RunnerOwner, error) {
	var owner RunnerOwner
	err := s.q().QueryRowContext(ctx, `SELECT owner_user_id,(shareable<>0),(team_shared<>0) FROM tokens WHERE name=? AND revoked_at IS NULL`, name).Scan(&owner.UserID, &owner.Shareable, &owner.TeamShared)
	if errors.Is(err, sql.ErrNoRows) {
		return RunnerOwner{}, ErrNotFound
	}
	return owner, err
}

// UsersWithRunners returns the people who have a runner of their own: an
// active runner token, whether or not the runner is online.
func (s *Store) UsersWithRunners(ctx context.Context) (map[string]bool, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT DISTINCT owner_user_id FROM tokens WHERE role=? AND owner_user_id<>'' AND revoked_at IS NULL`, RoleRunner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		users[id] = true
	}
	return users, rows.Err()
}

// TokenOwner returns the person an active token belongs to, or "" for none.
func (s *Store) TokenOwner(ctx context.Context, tokenID string) (string, error) {
	var owner string
	err := s.q().QueryRowContext(ctx, `SELECT owner_user_id FROM tokens WHERE id=? AND revoked_at IS NULL`, tokenID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return owner, err
}

// PersonalRunner is a person's runner token, as they see it.
type PersonalRunner struct {
	Name       string     `json:"name"`
	Shareable  bool       `json:"shareable"`
	TeamShared bool       `json:"team_shared"`
	Prefix     string     `json:"prefix"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

// UserRunners lists a person's active runner tokens, oldest first.
func (s *Store) UserRunners(ctx context.Context, userID string) ([]PersonalRunner, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT name,(shareable<>0),(team_shared<>0),prefix,created_at,last_used_at FROM tokens WHERE role=? AND owner_user_id=? AND revoked_at IS NULL ORDER BY created_at,id`, RoleRunner, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runners := []PersonalRunner{}
	for rows.Next() {
		var runner PersonalRunner
		var created string
		var used sql.NullString
		if err := rows.Scan(&runner.Name, &runner.Shareable, &runner.TeamShared, &runner.Prefix, &created, &used); err != nil {
			return nil, err
		}
		runner.CreatedAt = *parseTime(sql.NullString{String: created, Valid: true})
		runner.LastUsedAt = parseTime(used)
		runners = append(runners, runner)
	}
	return runners, rows.Err()
}

// ErrNotYourRunner means the runner token belongs to someone else, or to no one.
var ErrNotYourRunner = errors.New("that runner is not yours")

// checkUserRunner confirms that name is one of userID's runner tokens.
func (s *Store) checkUserRunner(ctx context.Context, q querier, name, userID string) error {
	var owner, role string
	err := q.QueryRowContext(ctx, `SELECT owner_user_id,role FROM tokens WHERE name=? AND revoked_at IS NULL`, name).Scan(&owner, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if userID == "" || owner != userID || role != RoleRunner {
		return ErrNotYourRunner
	}
	return nil
}

// SetRunnerShareable turns sharing on or off for one of userID's runners.
func (s *Store) SetRunnerShareable(ctx context.Context, name, userID string, shareable bool) error {
	return s.inTx(ctx, func(tx querier) error {
		if err := s.checkUserRunner(ctx, tx, name, userID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE tokens SET shareable=? WHERE name=? AND revoked_at IS NULL`, boolToInt(shareable), name)
		return err
	})
}

// SetRunnerTeamShared turns sharing with the owner's teams on or off for one
// of userID's runners.
func (s *Store) SetRunnerTeamShared(ctx context.Context, name, userID string, shared bool) error {
	return s.inTx(ctx, func(tx querier) error {
		if err := s.checkUserRunner(ctx, tx, name, userID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE tokens SET team_shared=? WHERE name=? AND revoked_at IS NULL`, boolToInt(shared), name)
		return err
	})
}

// RevokeUserRunner ends one of userID's runner tokens; the runner leaves the
// fleet.
func (s *Store) RevokeUserRunner(ctx context.Context, name, userID string) error {
	if err := s.checkUserRunner(ctx, s.q(), name, userID); err != nil {
		return err
	}
	return s.RevokeToken(ctx, name)
}
