package tickets

import (
	"context"
	"strings"
	"testing"
)

func TestBranchNamesSayWhatTheJobIs(t *testing.T) {
	for _, tc := range []struct{ kind, title, ref, want string }{
		{KindFeature, "Add dark mode", "", "feature/add-dark-mode-7769e8"},
		{KindBug, "Login crashes on Safari!", "", "bug-fix/login-crashes-on-safari-7769e8"},
		{KindFeature, "  ---  ", "", "feature/7769e8"},
		{KindFeature, "Café: über-fast — résumé parsing…", "", "feature/caf-ber-fast-r-sum-parsing-7769e8"},
		{KindFeature, strings.Repeat("word ", 30), "", "feature/" + strings.TrimSuffix(strings.Repeat("word-", 9), "-") + "-7769e8"},
		{KindFeature, "Add dark mode", "ENG-42", "feature/eng-42-add-dark-mode-7769e8"},
		{KindBug, "Login crashes on Safari!", "123", "bug-fix/123-login-crashes-on-safari-7769e8"},
		{KindFeature, "  ---  ", "ENG-42", "feature/eng-42-7769e8"},
	} {
		if got := BranchFor(tc.kind, tc.title, "t_7769e8396643c061", tc.ref); got != tc.want {
			t.Errorf("BranchFor(%q, %q, %q) = %q, want %q", tc.kind, tc.title, tc.ref, got, tc.want)
		}
	}
}

func TestKindsComeFromTheFormOrTheIssuesLabels(t *testing.T) {
	for in, want := range map[string]string{"": KindFeature, "Feature": KindFeature, "bug": KindBug, "bug-fix": KindBug, "BUGFIX": KindBug} {
		if got, err := NormalizeKind(in); err != nil || got != want {
			t.Errorf("NormalizeKind(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := NormalizeKind("chore"); err == nil {
		t.Error("NormalizeKind(chore) took an unknown kind")
	}
	for _, labels := range [][]string{{"Bug"}, {"machinist", "type: bug"}, {"kind:Bug-Fix"}} {
		if got := KindFromLabels(labels); got != KindBug {
			t.Errorf("KindFromLabels(%q) = %q, want bug", labels, got)
		}
	}
	for _, labels := range [][]string{nil, {"enhancement", "debug", "bugs-later"}} {
		if got := KindFromLabels(labels); got != KindFeature {
			t.Errorf("KindFromLabels(%q) = %q, want feature", labels, got)
		}
	}
}

func TestANewJobKeepsTheBranchItWasGiven(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()
	ticket, _, err := store.CreateTicket(ctx, NewTicket{Source: "run", Repo: "owner/repo", Title: "Fix the login crash", Body: "Fix the login crash", Agent: "default", Kind: KindBug, SourceKey: "run:1"})
	if err != nil {
		t.Fatal(err)
	}
	want := "bug-fix/fix-the-login-crash-" + ticket.ID[2:8]
	if ticket.Kind != KindBug || ticket.Branch() != want {
		t.Fatalf("ticket kind %q branch %q, want bug %q", ticket.Kind, ticket.Branch(), want)
	}
	again, err := store.Ticket(ctx, ticket.ID)
	if err != nil || again.Branch() != want {
		t.Fatalf("reloaded branch = %q, %v", again.Branch(), err)
	}
	if _, _, err := store.CreateTicket(ctx, NewTicket{Source: "run", Repo: "owner/repo", Title: "x", Body: "x", Agent: "default", Kind: "chore", SourceKey: "run:2"}); err == nil {
		t.Fatal("CreateTicket took an unknown kind")
	}
	// A job from before kinds keeps its machinist/<id> branch.
	if legacy := (Ticket{ID: "t_1"}); legacy.Branch() != "machinist/t_1" {
		t.Fatalf("legacy branch = %q", legacy.Branch())
	}
}
