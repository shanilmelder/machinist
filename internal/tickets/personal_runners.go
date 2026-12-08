package tickets

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Personal runners. A runner token, and so the runner that uses it, may belong
// to a person, and so may a job. A person's runner works for that person. A
// shareable one also helps people who have no runner of their own. A runner
// that belongs to no one is shared, as every runner was before.

// RunnerOwner is who a runner belongs to.
type RunnerOwner struct {
	// UserID is empty for a shared runner.
	UserID string
	// Shareable lets a person's runner take the jobs of people who have no
	// runner of their own, and jobs with no person behind them.
	Shareable bool
}

// MayClaim reports whether a runner may take a job that belongs to
// ticketOwner (empty for no one). ownerHasRunner is whether ticketOwner has a
// runner of their own, online or not: their jobs then wait for it, so a job
// never runs on someone else's machine, with their logins, when its owner
// has a machine of their own.
func MayClaim(runner RunnerOwner, ticketOwner string, ownerHasRunner bool) bool {
	if ticketOwner == runner.UserID {
		return true
	}
	if runner.UserID != "" && !runner.Shareable {
		return false
	}
	return ticketOwner == "" || !ownerHasRunner
}

// RunnerOwnership returns who the runner token called name belongs to.
func (s *Store) RunnerOwnership(ctx context.Context, name string) (RunnerOwner, error) {
	var owner RunnerOwner
	err := s.q().QueryRowContext(ctx, `SELECT owner_user_id,(shareable<>0) FROM tokens WHERE name=? AND revoked_at IS NULL`, name).Scan(&owner.UserID, &owner.Shareable)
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
	Prefix     string     `json:"prefix"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

// UserRunners lists a person's active runner tokens, oldest first.
func (s *Store) UserRunners(ctx context.Context, userID string) ([]PersonalRunner, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT name,(shareable<>0),prefix,created_at,last_used_at FROM tokens WHERE role=? AND owner_user_id=? AND revoked_at IS NULL ORDER BY created_at,id`, RoleRunner, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runners := []PersonalRunner{}
	for rows.Next() {
		var runner PersonalRunner
		var created string
		var used sql.NullString
		if err := rows.Scan(&runner.Name, &runner.Shareable, &runner.Prefix, &created, &used); err != nil {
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

// RevokeUserRunner ends one of userID's runner tokens; the runner leaves the
// fleet.
func (s *Store) RevokeUserRunner(ctx context.Context, name, userID string) error {
	if err := s.checkUserRunner(ctx, s.q(), name, userID); err != nil {
		return err
	}
	return s.RevokeToken(ctx, name)
}
