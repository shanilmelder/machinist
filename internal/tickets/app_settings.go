package tickets

import (
	"context"
	"database/sql"
	"errors"
)

// Settings an admin makes in the web app, rather than in config.yaml.
const (
	// SettingEmail is the mail server invites are sent through, as JSON.
	SettingEmail = "email"
	// SettingRequireTwoFactor is "true" when every member must sign in with
	// a code from an authenticator app.
	SettingRequireTwoFactor = "require_two_factor"
)

// Setting reads the value of the setting name, or ErrNotFound.
func (s *Store) Setting(ctx context.Context, name string) (string, error) {
	var value string
	err := s.q().QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, name).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return value, err
}

// SetSetting saves value as the setting name.
func (s *Store) SetSetting(ctx context.Context, name, value string) error {
	nowStamp := stamp(s.now().UTC())
	return s.inTx(ctx, func(tx querier) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM app_settings WHERE name = ?`, name); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO app_settings(name, value, updated_at) VALUES(?, ?, ?)`, name, value, nowStamp)
		return err
	})
}

// DeleteSetting removes the setting name, if it is set.
func (s *Store) DeleteSetting(ctx context.Context, name string) error {
	_, err := s.q().ExecContext(ctx, `DELETE FROM app_settings WHERE name = ?`, name)
	return err
}
