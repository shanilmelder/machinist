package tickets

import (
	"errors"
	"regexp"
	"testing"
)

func newTwoFactorMember(t *testing.T, store *Store) User {
	t.Helper()
	invite, _, err := store.CreateInvite(t.Context(), UserRoleMember, "", "ada@contoso.com", "cli")
	if err != nil {
		t.Fatal(err)
	}
	result, err := store.AcceptInviteWithPassword(t.Context(), invite.ID, "Ada", "hash")
	if err != nil {
		t.Fatal(err)
	}
	return result.User
}

func TestTwoFactorTurnsOnOnlyOnceConfirmed(t *testing.T) {
	store, _ := openAuthTestStore(t)
	ctx := t.Context()
	user := newTwoFactorMember(t, store)
	if on, err := store.HasTwoFactor(ctx, user.ID); err != nil || on {
		t.Fatalf("on before set up = %v, %v", on, err)
	}
	if err := store.StartTwoFactor(ctx, user.ID, "sealed-1"); err != nil {
		t.Fatal(err)
	}
	// Starting again replaces an app not yet confirmed.
	if err := store.StartTwoFactor(ctx, user.ID, "sealed-2"); err != nil {
		t.Fatal(err)
	}
	if on, _ := store.HasTwoFactor(ctx, user.ID); on {
		t.Fatal("on before a code confirmed it")
	}
	if err := store.ConfirmTwoFactor(ctx, user.ID, 100, []string{"h1", "h2"}); err != nil {
		t.Fatal(err)
	}
	factor, err := store.TwoFactorOf(ctx, user.ID)
	if err != nil || !factor.On() || factor.Secret != "sealed-2" || factor.LastStep != 100 || factor.RecoveryCodes != 2 {
		t.Fatalf("factor = %+v, %v", factor, err)
	}
	if err := store.StartTwoFactor(ctx, user.ID, "sealed-3"); !errors.Is(err, ErrTwoFactorOn) {
		t.Fatalf("set up over one that is on: %v", err)
	}
	if err := store.ConfirmTwoFactor(ctx, user.ID, 101, nil); !errors.Is(err, ErrTwoFactorOn) {
		t.Fatalf("confirmed twice: %v", err)
	}
	users, err := store.ListUsers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, listed := range users {
		if listed.ID == user.ID && !listed.TwoFactor {
			t.Fatal("the members list does not show two-factor authentication on")
		}
	}
}

func TestEachCodeAndRecoveryCodeWorksOnce(t *testing.T) {
	store, _ := openAuthTestStore(t)
	ctx := t.Context()
	user := newTwoFactorMember(t, store)
	codes, hashes, err := NewRecoveryCodes()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.StartTwoFactor(ctx, user.ID, "sealed"); err != nil {
		t.Fatal(err)
	}
	if err := store.ConfirmTwoFactor(ctx, user.ID, 100, hashes); err != nil {
		t.Fatal(err)
	}
	// The code that confirmed it, the next, that one again, and an older one.
	for _, try := range []struct {
		step int64
		want bool
	}{{100, false}, {101, true}, {101, false}, {99, false}, {103, true}} {
		if used, err := store.UseTwoFactorStep(ctx, user.ID, try.step); err != nil || used != try.want {
			t.Fatalf("step %d used = %v, %v; want %v", try.step, used, err, try.want)
		}
	}
	if used, err := store.UseRecoveryCode(ctx, user.ID, codes[0]); err != nil || !used {
		t.Fatalf("recovery code = %v, %v", used, err)
	}
	if used, _ := store.UseRecoveryCode(ctx, user.ID, codes[0]); used {
		t.Fatal("a recovery code worked twice")
	}
	if used, _ := store.UseRecoveryCode(ctx, user.ID, "nope-nope-nope"); used {
		t.Fatal("a made-up recovery code worked")
	}
	if factor, _ := store.TwoFactorOf(ctx, user.ID); factor.RecoveryCodes != RecoveryCodeCount-1 {
		t.Fatalf("recovery codes left = %d", factor.RecoveryCodes)
	}
	if err := store.RemoveTwoFactor(ctx, user.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.RemoveTwoFactor(ctx, user.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed twice: %v", err)
	}
}

func TestAChallengeEndsAfterTooManyWrongCodes(t *testing.T) {
	store, _ := openAuthTestStore(t)
	ctx := t.Context()
	user := newTwoFactorMember(t, store)
	secret, _, err := store.CreateTwoFactorChallenge(ctx, user.ID, "password", "/#/jobs")
	if err != nil {
		t.Fatal(err)
	}
	challenge, err := store.TwoFactorChallengeFor(ctx, secret)
	if err != nil || challenge.UserID != user.ID || challenge.Method != "password" || challenge.ReturnTo != "/#/jobs" {
		t.Fatalf("challenge = %+v, %v", challenge, err)
	}
	for attempt := 1; attempt < TwoFactorChallengeAttempts; attempt++ {
		if err := store.FailTwoFactorChallenge(ctx, secret); err != nil {
			t.Fatalf("wrong code %d: %v", attempt, err)
		}
	}
	if err := store.FailTwoFactorChallenge(ctx, secret); !errors.Is(err, ErrTwoFactorChallengeSpent) {
		t.Fatalf("last wrong code: %v", err)
	}
	if _, err := store.TwoFactorChallengeFor(ctx, secret); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a spent challenge is still there: %v", err)
	}
	if _, err := store.TwoFactorChallengeFor(ctx, "not-a-challenge"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("made-up challenge: %v", err)
	}
}

func TestRecoveryCodesAreDistinctAndReadable(t *testing.T) {
	codes, hashes, err := NewRecoveryCodes()
	if err != nil {
		t.Fatal(err)
	}
	shape := regexp.MustCompile(`^[a-z2-9]{4}-[a-z2-9]{4}-[a-z2-9]{4}$`)
	seen := map[string]bool{}
	for i, code := range codes {
		if !shape.MatchString(code) {
			t.Fatalf("code %q is not shaped like xxxx-xxxx-xxxx", code)
		}
		if seen[code] {
			t.Fatalf("code %q came twice", code)
		}
		seen[code] = true
		if hashes[i] != hashToken(NormalizeRecoveryCode(" "+code+" ")) {
			t.Fatalf("hash of %q does not match its normalized form", code)
		}
	}
}
