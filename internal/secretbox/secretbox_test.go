package secretbox

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

var key = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))

func TestSealedSecretsOpenOnlyForTheirPlace(t *testing.T) {
	box, err := New(key)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := box.Seal("the-pat", "usr_1/azure_devops")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, "the-pat") || !strings.HasPrefix(sealed, "v1:") {
		t.Fatalf("sealed = %q", sealed)
	}
	if got, err := box.Open(sealed, "usr_1/azure_devops"); err != nil || got != "the-pat" {
		t.Fatalf("Open = %q, %v", got, err)
	}
	if _, err := box.Open(sealed, "usr_2/azure_devops"); !errors.Is(err, ErrOpen) {
		t.Fatalf("another place opened it: %v", err)
	}
	other, _ := New(hex.EncodeToString([]byte("fedcba9876543210fedcba9876543210")))
	if _, err := other.Open(sealed, "usr_1/azure_devops"); !errors.Is(err, ErrOpen) {
		t.Fatalf("another key opened it: %v", err)
	}
	again, _ := box.Seal("the-pat", "usr_1/azure_devops")
	if again == sealed {
		t.Fatal("two seals of one secret match")
	}
}

func TestNewRefusesKeysOfTheWrongLength(t *testing.T) {
	for _, bad := range []string{"", "short", base64.StdEncoding.EncodeToString([]byte("sixteen bytes!!!"))} {
		if _, err := New(bad); err == nil || !strings.Contains(err.Error(), KeyEnv) {
			t.Errorf("New(%q) = %v", bad, err)
		}
	}
}
