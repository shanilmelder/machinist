// Package totp makes and checks the six-digit codes of authenticator apps,
// such as Google Authenticator, 1Password or Microsoft Authenticator: the
// time-based one-time passwords of RFC 6238, with the defaults every app
// understands (SHA-1, six digits, a new code every thirty seconds).
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	// Digits is how long a code is.
	Digits = 6
	// Period is how long each code lasts.
	Period = 30 * time.Second
	// skew is how many periods either side of now a code is still accepted
	// in, for clocks that drift and people who type slowly.
	skew = 1
	// secretBytes is the length of a new secret: 160 bits, as RFC 4226
	// recommends for HMAC-SHA-1.
	secretBytes = 20
)

var encoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// ErrInvalidCode means a code is not the one an authenticator app shows now,
// or was used already.
var ErrInvalidCode = errors.New("that code is not right; check your authenticator app's clock and try the newest code")

// NewSecret is a new random secret, in the base32 an authenticator app is
// given.
func NewSecret() (string, error) {
	buffer := make([]byte, secretBytes)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return encoding.EncodeToString(buffer), nil
}

// Step is the period t falls in, counted from the Unix epoch.
func Step(t time.Time) int64 {
	return t.Unix() / int64(Period/time.Second)
}

// Code is the code for secret in the period step.
func Code(secret string, step int64) (string, error) {
	key, err := decode(secret)
	if err != nil {
		return "", err
	}
	return hotp(key, step), nil
}

// Verify checks code against secret at now, and says which period it was for.
// A code is refused unless its period is after last, the period of the code
// used before, so each code works once.
func Verify(secret, code string, now time.Time, last int64) (int64, error) {
	code = Normalize(code)
	if len(code) != Digits {
		return 0, ErrInvalidCode
	}
	key, err := decode(secret)
	if err != nil {
		return 0, err
	}
	current := Step(now)
	for step := current - skew; step <= current+skew; step++ {
		if step <= last {
			continue
		}
		if hmac.Equal([]byte(hotp(key, step)), []byte(code)) {
			return step, nil
		}
	}
	return 0, ErrInvalidCode
}

// Normalize is code without the spaces and dashes people type or paste in it.
func Normalize(code string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' || r == '\t' {
			return -1
		}
		return r
	}, strings.TrimSpace(code))
}

// LooksLikeCode reports whether text is shaped like an authenticator code,
// rather than a recovery code.
func LooksLikeCode(text string) bool {
	text = Normalize(text)
	if len(text) != Digits {
		return false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// URI is the otpauth:// link an authenticator app adds an account from, as
// its QR code holds: issuer names the service and account the person.
func URI(issuer, account, secret string) string {
	label := url.PathEscape(issuer + ":" + account)
	query := url.Values{}
	query.Set("secret", secret)
	query.Set("issuer", issuer)
	query.Set("algorithm", "SHA1")
	query.Set("digits", fmt.Sprint(Digits))
	query.Set("period", fmt.Sprint(int(Period/time.Second)))
	return "otpauth://totp/" + label + "?" + query.Encode()
}

func decode(secret string) ([]byte, error) {
	key, err := encoding.DecodeString(strings.ToUpper(strings.TrimRight(Normalize(secret), "=")))
	if err != nil || len(key) == 0 {
		return nil, errors.New("totp: the secret is not base32")
	}
	return key, nil
}

// hotp is RFC 4226's HOTP of key at counter step.
func hotp(key []byte, step int64) string {
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(step))
	mac := hmac.New(sha1.New, key)
	mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%0*d", Digits, value%1_000_000)
}
