// Package secretbox seals the secrets Machinist keeps for people, such as the
// Azure DevOps tokens they link to their accounts, with a key the operator
// holds outside the database: a copy of the database alone reveals none of them.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
)

// KeyEnv names the environment variable that holds the key: 32 random bytes,
// written in base64 or hex, such as the output of openssl rand -base64 32.
const KeyEnv = "MACHINIST_SECRET_KEY"

// version starts every sealed secret, so a later scheme can tell its own apart.
const version = "v1:"

// ErrOpen means a sealed secret could not be opened: it was sealed with
// another key, for another place, or was changed since.
var ErrOpen = errors.New("secretbox: the secret could not be opened with this key")

// Box seals and opens secrets with one key.
type Box struct{ aead cipher.AEAD }

// New makes a Box from a key as KeyEnv holds it.
func New(key string) (*Box, error) {
	raw, err := decodeKey(strings.TrimSpace(key))
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

func decodeKey(key string) ([]byte, error) {
	for _, decode := range []func(string) ([]byte, error){
		base64.StdEncoding.DecodeString,
		base64.RawStdEncoding.DecodeString,
		base64.URLEncoding.DecodeString,
		base64.RawURLEncoding.DecodeString,
		hex.DecodeString,
	} {
		if raw, err := decode(key); err == nil && len(raw) == 32 {
			return raw, nil
		}
	}
	return nil, errors.New(KeyEnv + " must be 32 random bytes in base64 or hex; make one with: openssl rand -base64 32")
}

// Seal encrypts secret for place, which names where it is kept, such as a
// person and a provider: a sealed secret opens only for the place it was sealed
// for, so one cannot be copied onto another person's row.
func (b *Box) Seal(secret, place string) (string, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := b.aead.Seal(nonce, nonce, []byte(secret), []byte(place))
	return version + base64.RawStdEncoding.EncodeToString(sealed), nil
}

// Open decrypts a secret Seal sealed for place.
func (b *Box) Open(sealed, place string) (string, error) {
	encoded, ok := strings.CutPrefix(sealed, version)
	if !ok {
		return "", ErrOpen
	}
	raw, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil || len(raw) < b.aead.NonceSize() {
		return "", ErrOpen
	}
	nonce, ciphertext := raw[:b.aead.NonceSize()], raw[b.aead.NonceSize():]
	plain, err := b.aead.Open(nil, nonce, ciphertext, []byte(place))
	if err != nil {
		return "", ErrOpen
	}
	return string(plain), nil
}
