package tickets

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const (
	// TwoFactorChallengePrefix starts every secret of a sign-in that waits
	// for a code.
	TwoFactorChallengePrefix = "m2fa_"
	// TwoFactorChallengeTTL is how long a member has to enter their code
	// after their password or account let them in.
	TwoFactorChallengeTTL = 10 * time.Minute
	// TwoFactorChallengeAttempts is how many wrong codes one sign-in takes
	// before it must start again.
	TwoFactorChallengeAttempts = 5
	// RecoveryCodeCount is how many recovery codes a member is given.
	RecoveryCodeCount = 10
	// recoveryCodeAlphabet leaves out letters and digits read as one another.
	recoveryCodeAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"
)

var (
	// ErrTwoFactorOn means the member already uses two-factor authentication.
	ErrTwoFactorOn = errors.New("two-factor authentication is already on")
	// ErrTwoFactorChallengeSpent means a sign-in took too many wrong codes.
	ErrTwoFactorChallengeSpent = errors.New("too many wrong codes; sign in again")
)

// TwoFactor is a member's authenticator app: the secret it makes codes from,
// sealed, and the period of the last code used, which never works again.
type TwoFactor struct {
	UserID string
	// Secret is sealed with the control plane's secret key.
	Secret string
	// ConfirmedAt is when the member first entered a code from their app,
	// which turned two-factor authentication on; nil while they set it up.
	ConfirmedAt   *time.Time
	LastStep      int64
	RecoveryCodes int // how many recovery codes are left unused
	CreatedAt     time.Time
}

// On reports whether signing in asks for a code.
func (t TwoFactor) On() bool { return t.ConfirmedAt != nil }

// TwoFactorChallenge is a sign-in that waits for the member's code: their
// password or account let them in, and Method says which.
type TwoFactorChallenge struct {
	UserID   string
	Method   string
	ReturnTo string
	Attempts int
}

// MembersWithoutTwoFactor counts the active members whose sign-in asks for
// no code.
func (s *Store) MembersWithoutTwoFactor(ctx context.Context) (int, error) {
	var count int
	err := s.q().QueryRowContext(ctx, `
		SELECT COUNT(*) FROM users u
		WHERE u.disabled_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM two_factor t WHERE t.user_id = u.id AND t.confirmed_at IS NOT NULL)`).Scan(&count)
	return count, err
}

// TwoFactorOf is a member's authenticator app, set up or on, or ErrNotFound
// when they have none.
func (s *Store) TwoFactorOf(ctx context.Context, userID string) (TwoFactor, error) {
	return twoFactorIn(ctx, s.q(), userID)
}

func twoFactorIn(ctx context.Context, q querier, userID string) (TwoFactor, error) {
	var (
		factor    TwoFactor
		confirmed sql.NullString
		created   string
	)
	err := q.QueryRowContext(ctx, `
		SELECT user_id, secret, confirmed_at, last_step, created_at,
			(SELECT COUNT(*) FROM two_factor_recovery_codes c WHERE c.user_id = t.user_id AND c.used_at IS NULL)
		FROM two_factor t WHERE user_id = ?`, userID).
		Scan(&factor.UserID, &factor.Secret, &confirmed, &factor.LastStep, &created, &factor.RecoveryCodes)
	if errors.Is(err, sql.ErrNoRows) {
		return TwoFactor{}, ErrNotFound
	}
	if err != nil {
		return TwoFactor{}, err
	}
	factor.ConfirmedAt = parseTime(confirmed)
	factor.CreatedAt = *parseTime(sql.NullString{String: created, Valid: true})
	return factor, nil
}

// HasTwoFactor reports whether signing in as the member asks for a code.
func (s *Store) HasTwoFactor(ctx context.Context, userID string) (bool, error) {
	factor, err := s.TwoFactorOf(ctx, userID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return factor.On(), err
}

// StartTwoFactor keeps a new sealed secret for the member to add to their
// authenticator app, in place of one they began setting up before. Signing in
// asks for no code until they confirm it.
func (s *Store) StartTwoFactor(ctx context.Context, userID, sealedSecret string) error {
	if sealedSecret == "" {
		return errors.New("two-factor authentication needs a secret")
	}
	nowStamp := stamp(s.now().UTC())
	return s.inTx(ctx, func(tx querier) error {
		if _, err := userInTx(ctx, tx, userID); err != nil {
			return err
		}
		factor, err := twoFactorIn(ctx, tx, userID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if err == nil && factor.On() {
			return ErrTwoFactorOn
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM two_factor WHERE user_id = ?`, userID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO two_factor(user_id, secret, confirmed_at, last_step, created_at, updated_at) VALUES(?, ?, NULL, 0, ?, ?)`,
			userID, sealedSecret, nowStamp, nowStamp)
		return err
	})
}

// ConfirmTwoFactor turns two-factor authentication on, once the member
// entered the code for step from the app they are setting up, and gives them
// the recovery codes whose hashes are given, in place of any before.
func (s *Store) ConfirmTwoFactor(ctx context.Context, userID string, step int64, recoveryHashes []string) error {
	nowStamp := stamp(s.now().UTC())
	return s.inTx(ctx, func(tx querier) error {
		res, err := tx.ExecContext(ctx, `UPDATE two_factor SET confirmed_at = ?, last_step = ?, updated_at = ? WHERE user_id = ? AND confirmed_at IS NULL`,
			nowStamp, step, nowStamp, userID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			if _, err := twoFactorIn(ctx, tx, userID); err != nil {
				return err
			}
			return ErrTwoFactorOn
		}
		return replaceRecoveryCodes(ctx, tx, userID, recoveryHashes, nowStamp)
	})
}

// UseTwoFactorStep spends the member's code for step, and reports false when
// a code for that period or a later one was used already: each works once,
// even when two sign-ins race with the same code.
func (s *Store) UseTwoFactorStep(ctx context.Context, userID string, step int64) (bool, error) {
	res, err := s.q().ExecContext(ctx, `UPDATE two_factor SET last_step = ?, updated_at = ? WHERE user_id = ? AND confirmed_at IS NOT NULL AND last_step < ?`,
		step, stamp(s.now().UTC()), userID, step)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// UseRecoveryCode spends one of the member's recovery codes, and reports
// false when it is not one of theirs or was used already.
func (s *Store) UseRecoveryCode(ctx context.Context, userID, code string) (bool, error) {
	res, err := s.q().ExecContext(ctx, `UPDATE two_factor_recovery_codes SET used_at = ? WHERE user_id = ? AND code_hash = ? AND used_at IS NULL`,
		stamp(s.now().UTC()), userID, hashToken(NormalizeRecoveryCode(code)))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// ReplaceRecoveryCodes gives a member who uses two-factor authentication the
// recovery codes whose hashes are given, in place of all they had.
func (s *Store) ReplaceRecoveryCodes(ctx context.Context, userID string, hashes []string) error {
	nowStamp := stamp(s.now().UTC())
	return s.inTx(ctx, func(tx querier) error {
		factor, err := twoFactorIn(ctx, tx, userID)
		if err != nil {
			return err
		}
		if !factor.On() {
			return ErrNotFound
		}
		return replaceRecoveryCodes(ctx, tx, userID, hashes, nowStamp)
	})
}

func replaceRecoveryCodes(ctx context.Context, tx querier, userID string, hashes []string, nowStamp string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM two_factor_recovery_codes WHERE user_id = ?`, userID); err != nil {
		return err
	}
	for _, hash := range hashes {
		if _, err := tx.ExecContext(ctx, `INSERT INTO two_factor_recovery_codes(user_id, code_hash, used_at, created_at) VALUES(?, ?, NULL, ?)`, userID, hash, nowStamp); err != nil {
			return err
		}
	}
	return nil
}

// RemoveTwoFactor turns two-factor authentication off for a member, or ends
// setting it up, and drops their recovery codes and the sign-ins waiting for
// a code. It returns ErrNotFound when they had none.
func (s *Store) RemoveTwoFactor(ctx context.Context, userID string) error {
	return s.inTx(ctx, func(tx querier) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM two_factor_recovery_codes WHERE user_id = ?`, userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM two_factor_challenges WHERE user_id = ?`, userID); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM two_factor WHERE user_id = ?`, userID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// CreateTwoFactorChallenge starts a sign-in that waits for the member's code,
// after method let them in, and returns its secret once.
func (s *Store) CreateTwoFactorChallenge(ctx context.Context, userID, method, returnTo string) (string, time.Time, error) {
	secretHex, err := randomHex(32)
	if err != nil {
		return "", time.Time{}, err
	}
	secret := TwoFactorChallengePrefix + secretHex
	now := s.now().UTC()
	expires := now.Add(TwoFactorChallengeTTL)
	if returnTo == "" {
		returnTo = "/"
	}
	_, err = s.q().ExecContext(ctx, `INSERT INTO two_factor_challenges(token_hash, user_id, method, return_to, attempts, expires_at, created_at) VALUES(?, ?, ?, ?, 0, ?, ?)`,
		hashToken(secret), userID, truncateField(method, 64), truncateField(returnTo, 2048), stamp(expires), stamp(now))
	if err != nil {
		return "", time.Time{}, err
	}
	return secret, expires, nil
}

// TwoFactorChallengeFor is the sign-in a secret stands for, while it waits.
func (s *Store) TwoFactorChallengeFor(ctx context.Context, secret string) (TwoFactorChallenge, error) {
	if !strings.HasPrefix(secret, TwoFactorChallengePrefix) {
		return TwoFactorChallenge{}, ErrNotFound
	}
	var challenge TwoFactorChallenge
	err := s.q().QueryRowContext(ctx, `SELECT user_id, method, return_to, attempts FROM two_factor_challenges WHERE token_hash = ? AND expires_at > ?`,
		hashToken(secret), stamp(s.now().UTC())).
		Scan(&challenge.UserID, &challenge.Method, &challenge.ReturnTo, &challenge.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return TwoFactorChallenge{}, ErrNotFound
	}
	if err != nil {
		return TwoFactorChallenge{}, err
	}
	if challenge.Attempts >= TwoFactorChallengeAttempts {
		return TwoFactorChallenge{}, ErrTwoFactorChallengeSpent
	}
	return challenge, nil
}

// FailTwoFactorChallenge counts a wrong code against a sign-in, and ends it
// at TwoFactorChallengeAttempts, returning ErrTwoFactorChallengeSpent.
func (s *Store) FailTwoFactorChallenge(ctx context.Context, secret string) error {
	hash := hashToken(secret)
	spent := false
	err := s.inTx(ctx, func(tx querier) error {
		var attempts int
		err := tx.QueryRowContext(ctx, `SELECT attempts FROM two_factor_challenges WHERE token_hash = ?`, hash).Scan(&attempts)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		attempts++
		if attempts >= TwoFactorChallengeAttempts {
			// Returning an error here would roll the delete back.
			spent = true
			_, err := tx.ExecContext(ctx, `DELETE FROM two_factor_challenges WHERE token_hash = ?`, hash)
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE two_factor_challenges SET attempts = ? WHERE token_hash = ?`, attempts, hash)
		return err
	})
	if err == nil && spent {
		return ErrTwoFactorChallengeSpent
	}
	return err
}

// EndTwoFactorChallenge ends a sign-in that waited for a code.
func (s *Store) EndTwoFactorChallenge(ctx context.Context, secret string) error {
	_, err := s.q().ExecContext(ctx, `DELETE FROM two_factor_challenges WHERE token_hash = ?`, hashToken(secret))
	return err
}

// NewRecoveryCodes makes RecoveryCodeCount recovery codes, such as
// k7mq-2xhp-9tra, and the hashes the store keeps of them.
func NewRecoveryCodes() (codes, hashes []string, err error) {
	for range RecoveryCodeCount {
		code, err := recoveryCode()
		if err != nil {
			return nil, nil, err
		}
		codes = append(codes, code)
		hashes = append(hashes, hashToken(NormalizeRecoveryCode(code)))
	}
	return codes, hashes, nil
}

// recoveryCode is twelve random letters of recoveryCodeAlphabet, in groups
// of four: about 59 bits.
func recoveryCode() (string, error) {
	// Bytes from limit up are dropped, so each letter is as likely as the next.
	limit := 256 - 256%len(recoveryCodeAlphabet)
	var code strings.Builder
	buffer := make([]byte, 32)
	for letters := 0; letters < 12; {
		if _, err := rand.Read(buffer); err != nil {
			return "", err
		}
		for _, b := range buffer {
			if int(b) >= limit || letters == 12 {
				continue
			}
			if letters > 0 && letters%4 == 0 {
				code.WriteByte('-')
			}
			code.WriteByte(recoveryCodeAlphabet[int(b)%len(recoveryCodeAlphabet)])
			letters++
		}
	}
	return code.String(), nil
}

// NormalizeRecoveryCode is a recovery code as typed, in the form its hash is
// kept of: lower case, without spaces or dashes.
func NormalizeRecoveryCode(code string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == ' ' || r == '-' || r == '\t':
			return -1
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		}
		return r
	}, strings.TrimSpace(code))
}
