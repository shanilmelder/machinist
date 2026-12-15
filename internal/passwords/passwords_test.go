package passwords

import (
	"errors"
	"strings"
	"testing"
)

func TestAHashChecksItsOwnPasswordAlone(t *testing.T) {
	hash, err := hashWith("correct horse battery", 1000)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "pbkdf2-sha256$1000$") {
		t.Fatalf("hash = %q", hash)
	}
	if err := Verify(hash, "correct horse battery"); err != nil {
		t.Fatalf("Verify(right) = %v", err)
	}
	if err := Verify(hash, "correct horse battery "); !errors.Is(err, ErrMismatch) {
		t.Fatalf("Verify(wrong) = %v, want ErrMismatch", err)
	}
}

func TestTwoHashesOfOnePasswordDiffer(t *testing.T) {
	a, _ := hashWith("same password here", 1000)
	b, _ := hashWith("same password here", 1000)
	if a == b {
		t.Fatal("two hashes of one password are equal: the salt is not random")
	}
}

func TestVerifyRefusesWhatIsNotAHash(t *testing.T) {
	for _, hash := range []string{"", "plain", "bcrypt$1$a$b", "pbkdf2-sha256$x$AA$AA", "pbkdf2-sha256$0$AA$AA", "pbkdf2-sha256$1000$!!$AA", "pbkdf2-sha256$1000$AA$"} {
		if err := Verify(hash, "anything at all"); err == nil || errors.Is(err, ErrMismatch) {
			t.Errorf("Verify(%q) = %v, want a format error", hash, err)
		}
	}
}

func TestNewHashesUseTheFullWorkFactor(t *testing.T) {
	weak, _ := hashWith("some password ok", 1000)
	if !NeedsRehash(weak) {
		t.Fatal("a hash with 1000 iterations does not need a rehash")
	}
	if NeedsRehash("pbkdf2-sha256$600000$AA$AA") {
		t.Fatal("a hash at the full work factor needs a rehash")
	}
}

func TestCheckHoldsPasswordsToALength(t *testing.T) {
	for password, ok := range map[string]bool{
		"short":                       false,
		"            ":                false,
		"twelve chars":                true,
		"ünïcödé pässwörd":            true,
		strings.Repeat("a", 256):      true,
		strings.Repeat("a", 257):      false,
		"bad utf8 \xff\xfe here long": false,
	} {
		if err := Check(password); (err == nil) != ok {
			t.Errorf("Check(%q) = %v, want ok=%v", password, err, ok)
		}
	}
}
