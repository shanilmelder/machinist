package tickets

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const (
	// PasswordResetPrefix starts every password reset secret.
	PasswordResetPrefix = "mpwr_"
	// PasswordResetTTL is how long a password reset link works.
	PasswordResetTTL = time.Hour
)

// ErrEmailTaken means another member signs in with that email address.
var ErrEmailTaken = errors.New("another member signs in with that email address")

// Password is how a member signs in with an email address and a password.
type Password struct {
	UserID string
	// Email is the address they sign in with, lower case. It is theirs alone,
	// and apart from the profile email GitHub or Microsoft keep up to date.
	Email     string
	Hash      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// NormalizeEmail is an email address as Machinist keeps it, or "" when it is
// not one.
func NormalizeEmail(email string) string {
	email = strings.ToLower(strings.TrimSpace(email))
	at := strings.LastIndex(email, "@")
	if at < 1 || at == len(email)-1 || len(email) > 320 || strings.ContainsAny(email, " \t\r\n<>,;\"") {
		return ""
	}
	return email
}

// PasswordByEmail finds the password of the member who signs in with email,
// and the member. A disabled member is found too: the caller says so only
// once the password is right.
func (s *Store) PasswordByEmail(ctx context.Context, email string) (Password, User, error) {
	email = NormalizeEmail(email)
	if email == "" {
		return Password{}, User{}, ErrNotFound
	}
	var password Password
	var created, updated string
	err := s.q().QueryRowContext(ctx, `SELECT user_id, email, hash, created_at, updated_at FROM passwords WHERE email = ?`, email).
		Scan(&password.UserID, &password.Email, &password.Hash, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return Password{}, User{}, ErrNotFound
	}
	if err != nil {
		return Password{}, User{}, err
	}
	password.CreatedAt = *parseTime(sql.NullString{String: created, Valid: true})
	password.UpdatedAt = *parseTime(sql.NullString{String: updated, Valid: true})
	user, err := userInTx(ctx, s.q(), password.UserID)
	if err != nil {
		return Password{}, User{}, err
	}
	return password, user, nil
}

// PasswordOf is a member's password, or ErrNotFound when they have none.
func (s *Store) PasswordOf(ctx context.Context, userID string) (Password, error) {
	var password Password
	var created, updated string
	err := s.q().QueryRowContext(ctx, `SELECT user_id, email, hash, created_at, updated_at FROM passwords WHERE user_id = ?`, userID).
		Scan(&password.UserID, &password.Email, &password.Hash, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return Password{}, ErrNotFound
	}
	if err != nil {
		return Password{}, err
	}
	password.CreatedAt = *parseTime(sql.NullString{String: created, Valid: true})
	password.UpdatedAt = *parseTime(sql.NullString{String: updated, Valid: true})
	return password, nil
}

// SetPassword gives a member a password to sign in with as email, in place of
// any they had.
func (s *Store) SetPassword(ctx context.Context, userID, email, hash string) error {
	email = NormalizeEmail(email)
	if email == "" {
		return errors.New("enter a valid email address")
	}
	if hash == "" {
		return errors.New("a password needs a hash")
	}
	nowStamp := stamp(s.now().UTC())
	return s.inTx(ctx, func(tx querier) error {
		if _, err := userInTx(ctx, tx, userID); err != nil {
			return err
		}
		return upsertPassword(ctx, tx, userID, email, hash, nowStamp)
	})
}

func upsertPassword(ctx context.Context, tx querier, userID, email, hash, nowStamp string) error {
	var owner string
	err := tx.QueryRowContext(ctx, `SELECT user_id FROM passwords WHERE email = ?`, email).Scan(&owner)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && owner != userID {
		return ErrEmailTaken
	}
	res, err := tx.ExecContext(ctx, `UPDATE passwords SET email = ?, hash = ?, updated_at = ? WHERE user_id = ?`, email, hash, nowStamp, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO passwords(user_id, email, hash, created_at, updated_at) VALUES(?, ?, ?, ?, ?)`, userID, email, hash, nowStamp, nowStamp)
	return err
}

// RehashPassword replaces a member's password hash with a stronger one of the
// same password, unless the password changed meanwhile.
func (s *Store) RehashPassword(ctx context.Context, userID, oldHash, newHash string) error {
	_, err := s.q().ExecContext(ctx, `UPDATE passwords SET hash = ? WHERE user_id = ? AND hash = ?`, newHash, userID, oldHash)
	return err
}

// RemovePassword takes a member's password away, when they can sign in with
// GitHub or Microsoft instead.
func (s *Store) RemovePassword(ctx context.Context, userID string) error {
	return s.inTx(ctx, func(tx querier) error {
		if !hasPassword(ctx, tx, userID) {
			return ErrNotFound
		}
		user, err := userInTx(ctx, tx, userID)
		if err != nil {
			return err
		}
		if user.GitHubID == "" && !hasLinkedAccount(ctx, tx, userID, ProviderMicrosoft) {
			return ErrLastSignIn
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM password_resets WHERE user_id = ?`, userID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM passwords WHERE user_id = ?`, userID)
		return err
	})
}

// AcceptInviteWithPassword makes the member an email invite asks for, who
// signs in with the invite's email address and the password hash was made
// from. Following the invite's link proved the person holds that address.
func (s *Store) AcceptInviteWithPassword(ctx context.Context, inviteID, name, hash string) (GitHubLoginResult, error) {
	if hash == "" {
		return GitHubLoginResult{}, errors.New("a password needs a hash")
	}
	name = truncateField(strings.TrimSpace(name), 256)
	now := s.now().UTC()
	nowStamp := stamp(now)
	var result GitHubLoginResult
	var retErr error
	err := s.inTx(ctx, func(tx querier) error {
		if _, err := tx.ExecContext(ctx, `UPDATE auth_state SET id = id WHERE id = 1`); err != nil {
			return err
		}
		var invite Invite
		err := tx.QueryRowContext(ctx, `
			SELECT id, role, github_login, email, created_by FROM invites
			WHERE id = ? AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > ?`,
			inviteID, nowStamp,
		).Scan(&invite.ID, &invite.Role, &invite.GitHubLogin, &invite.Email, &invite.CreatedBy)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		email := NormalizeEmail(invite.Email)
		if invite.ID == "" || email == "" {
			result, retErr = GitHubLoginResult{Outcome: "denied_not_invited"}, ErrNotInvited
			return nil
		}
		var taken int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM passwords WHERE email = ?`, email).Scan(&taken); err != nil {
			return err
		}
		if taken > 0 {
			result, retErr = GitHubLoginResult{Outcome: "denied_email_taken"}, ErrEmailTaken
			return nil
		}
		idHex, err := randomHex(16)
		if err != nil {
			return err
		}
		user := User{ID: "usr_" + idHex, Role: invite.Role, Email: email, Name: name, InvitedBy: invite.CreatedBy, CreatedAt: now, UpdatedAt: now}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO users(id, role, github_id, github_login, email, name, avatar_url, invited_by, created_at, updated_at)
			VALUES(?, ?, NULL, '', ?, ?, '', ?, ?, ?)`,
			user.ID, user.Role, user.Email, user.Name, user.InvitedBy, nowStamp, nowStamp,
		); err != nil {
			return err
		}
		if err := upsertPassword(ctx, tx, user.ID, email, hash, nowStamp); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE invites SET accepted_by = ?, accepted_at = ? WHERE id = ?`, user.ID, nowStamp, invite.ID); err != nil {
			return err
		}
		result = GitHubLoginResult{User: user, Outcome: "invited", InviteID: invite.ID}
		return nil
	})
	if err != nil {
		return GitHubLoginResult{}, err
	}
	return result, retErr
}

// CreatePasswordReset makes a one-time secret that sets a new password for
// the member who signs in with a password, in place of any made before. It
// returns the secret once, and when it stops working.
func (s *Store) CreatePasswordReset(ctx context.Context, userID string) (string, time.Time, error) {
	secretHex, err := randomHex(32)
	if err != nil {
		return "", time.Time{}, err
	}
	secret := PasswordResetPrefix + secretHex
	now := s.now().UTC()
	expires := now.Add(PasswordResetTTL)
	err = s.inTx(ctx, func(tx querier) error {
		if !hasPassword(ctx, tx, userID) {
			return ErrNotFound
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM password_resets WHERE user_id = ?`, userID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO password_resets(token_hash, user_id, expires_at, created_at) VALUES(?, ?, ?, ?)`,
			hashToken(secret), userID, stamp(expires), stamp(now))
		return err
	})
	if err != nil {
		return "", time.Time{}, err
	}
	return secret, expires, nil
}

// PasswordResetFor is the member a reset secret is for, while it works.
func (s *Store) PasswordResetFor(ctx context.Context, secret string) (User, Password, error) {
	if !strings.HasPrefix(secret, PasswordResetPrefix) {
		return User{}, Password{}, ErrNotFound
	}
	var userID string
	err := s.q().QueryRowContext(ctx, `SELECT user_id FROM password_resets WHERE token_hash = ? AND expires_at > ?`, hashToken(secret), stamp(s.now().UTC())).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, Password{}, ErrNotFound
	}
	if err != nil {
		return User{}, Password{}, err
	}
	user, err := userInTx(ctx, s.q(), userID)
	if err != nil {
		return User{}, Password{}, err
	}
	if user.DisabledAt != nil {
		return User{}, Password{}, ErrUserDisabled
	}
	password, err := s.PasswordOf(ctx, userID)
	return user, password, err
}

// ResetPassword uses a reset secret, once, to give its member the password
// hash was made from, and signs them out everywhere.
func (s *Store) ResetPassword(ctx context.Context, secret, hash string) (User, error) {
	if !strings.HasPrefix(secret, PasswordResetPrefix) || hash == "" {
		return User{}, ErrNotFound
	}
	nowStamp := stamp(s.now().UTC())
	var user User
	err := s.inTx(ctx, func(tx querier) error {
		var userID string
		err := tx.QueryRowContext(ctx, `SELECT user_id FROM password_resets WHERE token_hash = ? AND expires_at > ?`, hashToken(secret), nowStamp).Scan(&userID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if user, err = userInTx(ctx, tx, userID); err != nil {
			return err
		}
		if user.DisabledAt != nil {
			return ErrUserDisabled
		}
		res, err := tx.ExecContext(ctx, `UPDATE passwords SET hash = ?, updated_at = ? WHERE user_id = ?`, hash, nowStamp, userID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM password_resets WHERE user_id = ?`, userID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE sessions SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`, nowStamp, userID)
		return err
	})
	return user, err
}

// RevokeUserSessions signs a member out of every browser but the session
// keep (empty for none).
func (s *Store) RevokeUserSessions(ctx context.Context, userID, keep string) error {
	_, err := s.q().ExecContext(ctx, `UPDATE sessions SET revoked_at = ? WHERE user_id = ? AND id <> ? AND revoked_at IS NULL`, stamp(s.now().UTC()), userID, keep)
	return err
}

func hasPassword(ctx context.Context, tx querier, userID string) bool {
	var found int
	return tx.QueryRowContext(ctx, `SELECT 1 FROM passwords WHERE user_id = ?`, userID).Scan(&found) == nil
}
