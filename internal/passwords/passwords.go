// Package passwords hashes and checks the passwords people sign in to
// Machinist with.
//
// A hash is PBKDF2 with HMAC-SHA256, at the work factor OWASP recommends, and
// is stored as "pbkdf2-sha256$<iterations>$<salt>$<key>" with base64 salt and
// key, so a later Machinist can raise the iterations and still check older
// hashes.
package passwords

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	scheme = "pbkdf2-sha256"
	// Iterations is how many rounds a new hash takes: OWASP's figure for
	// PBKDF2-HMAC-SHA256.
	Iterations = 600_000
	saltBytes  = 16
	keyBytes   = 32

	// MinLength and MaxLength bound a password, in characters. The upper
	// bound keeps one sign-in from costing much more than another.
	MinLength = 12
	MaxLength = 256
)

// ErrMismatch means a password is not the one a hash was made from.
var ErrMismatch = errors.New("passwords: wrong password")

// Check says what is wrong with password as a new password, or nil.
func Check(password string) error {
	if !utf8.ValidString(password) {
		return errors.New("a password must be text")
	}
	switch n := utf8.RuneCountInString(password); {
	case n < MinLength:
		return fmt.Errorf("use at least %d characters", MinLength)
	case n > MaxLength:
		return fmt.Errorf("use at most %d characters", MaxLength)
	}
	if strings.TrimSpace(password) == "" {
		return errors.New("a password cannot be only spaces")
	}
	return nil
}

// Hash makes a new hash of password, with a fresh salt.
func Hash(password string) (string, error) {
	return hashWith(password, Iterations)
}

func hashWith(password string, iterations int) (string, error) {
	salt := make([]byte, saltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, iterations, keyBytes)
	if err != nil {
		return "", err
	}
	return strings.Join([]string{
		scheme,
		strconv.Itoa(iterations),
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	}, "$"), nil
}

// Verify returns nil when password is the one hash was made from, and
// ErrMismatch when it is not.
func Verify(hash, password string) error {
	parts := strings.Split(hash, "$")
	if len(parts) != 4 || parts[0] != scheme {
		return errors.New("passwords: unknown hash format")
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations < 1 || iterations > 10*Iterations {
		return errors.New("passwords: bad iteration count")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil {
		return fmt.Errorf("passwords: salt: %w", err)
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || len(want) == 0 {
		return errors.New("passwords: bad key")
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iterations, len(want))
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return ErrMismatch
	}
	return nil
}

// NeedsRehash reports whether hash was made with less work than a new hash
// gets, so it is worth replacing once its password is known.
func NeedsRehash(hash string) bool {
	parts := strings.Split(hash, "$")
	if len(parts) != 4 || parts[0] != scheme {
		return true
	}
	iterations, err := strconv.Atoi(parts[1])
	return err != nil || iterations < Iterations
}

// dummy is a hash of no one's password, checked when no account matches an
// email so that a sign-in takes as long whether or not the account exists.
// It is made on first use, so programs that never check one pay nothing.
var dummy = sync.OnceValue(func() string {
	hash, _ := Hash("machinist-no-such-account")
	return hash
})

// Waste does the work of checking a password against no account.
func Waste(password string) {
	_ = Verify(dummy(), password)
}
