package examples

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runCheckoutScript(t *testing.T, failCount int, leaveGarbage bool) (string, int, []byte, error) {
	t.Helper()
	binDir := t.TempDir()
	workDir := t.TempDir()
	stateFile := filepath.Join(binDir, "attempts")
	branchFile := filepath.Join(binDir, "branch")

	// Fake gh that fails failCount times before succeeding.
	garbageLine := ""
	if leaveGarbage {
		garbageLine = "mkdir -p .git && echo partial > .git/HEAD\n"
	}
	ghScript := "#!/bin/sh\n" +
		"set -e\n" +
		"n=0\n" +
		"[ -f \"" + stateFile + "\" ] && n=$(cat \"" + stateFile + "\")\n" +
		"n=$((n + 1))\n" +
		"echo \"$n\" > \"" + stateFile + "\"\n" +
		"if [ \"$n\" -le " + string(rune('0'+failCount)) + " ]; then\n" +
		garbageLine +
		"  echo \"transient clone error $n\" >&2\n" +
		"  exit 1\n" +
		"fi\n" +
		"if [ -n \"$(ls -A .)\" ]; then\n" +
		"  echo \"destination path '.' already exists and is not an empty directory\" >&2\n" +
		"  exit 128\n" +
		"fi\n" +
		"mkdir -p .git\n" +
		"echo cloned > README.md\n"
	if err := os.WriteFile(filepath.Join(binDir, "gh"), []byte(ghScript), 0o700); err != nil {
		t.Fatal(err)
	}

	// Fake git that records git switch calls. The clone has commits.
	gitScript := "#!/bin/sh\n" +
		"if [ \"$1\" = rev-parse ]; then exit 0; fi\n" +
		"if [ \"$1\" = switch ] && [ \"$2\" = -c ]; then\n" +
		"  echo \"$3\" > \"" + branchFile + "\"\n" +
		"  exit 0\n" +
		"fi\n" +
		"exit 1\n"
	if err := os.WriteFile(filepath.Join(binDir, "git"), []byte(gitScript), 0o700); err != nil {
		t.Fatal(err)
	}

	scriptPath, err := filepath.Abs(filepath.Join("factory", "scripts", "checkout.sh"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", scriptPath)
	cmd.Dir = workDir
	cmd.Env = append(os.Environ(),
		"PATH="+binDir+":"+os.Getenv("PATH"),
		"MACHINIST_REPO=owner/repo",
		"MACHINIST_BRANCH=machinist/t_1",
		"MACHINIST_CLONE_RETRY_DELAY=0",
	)
	output, runErr := cmd.CombinedOutput()

	attempts := 0
	if raw, err := os.ReadFile(stateFile); err == nil {
		for _, ch := range strings.TrimSpace(string(raw)) {
			if ch >= '0' && ch <= '9' {
				attempts = attempts*10 + int(ch-'0')
			}
		}
	}
	branchBytes, _ := os.ReadFile(branchFile)
	return strings.TrimSpace(string(branchBytes)), attempts, output, runErr
}

func TestCheckoutRetriesTransientCloneFailures(t *testing.T) {
	branch, attempts, output, err := runCheckoutScript(t, 2, true)
	if err != nil {
		t.Fatalf("checkout.sh failed after 2 transient errors: %v\noutput:\n%s", err, output)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3\noutput:\n%s", attempts, output)
	}
	if branch != "machinist/t_1" {
		t.Fatalf("branch = %q, want machinist/t_1", branch)
	}
}

func TestCheckoutGivesUpAfterThreeCloneFailures(t *testing.T) {
	_, attempts, output, err := runCheckoutScript(t, 5, false)
	if err == nil {
		t.Fatalf("expected checkout.sh to fail after 3 attempts, output:\n%s", output)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3\noutput:\n%s", attempts, output)
	}
}

func TestCheckoutSucceedsOnFirstAttempt(t *testing.T) {
	branch, attempts, output, err := runCheckoutScript(t, 0, false)
	if err != nil {
		t.Fatalf("checkout.sh failed: %v\noutput:\n%s", err, output)
	}
	if attempts != 1 || branch != "machinist/t_1" {
		t.Fatalf("attempts = %d, branch = %q", attempts, branch)
	}
}

// emptyRepoCheckout runs checkout.sh with real git against an empty bare
// repository, through a fake gh that clones it. With race, another job pushes
// a first commit between this job's clone and its push.
func emptyRepoCheckout(t *testing.T, race bool) (bare, work string, output []byte) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	bare = filepath.Join(root, "remote.git")
	work = filepath.Join(root, "work")
	binDir := filepath.Join(root, "bin")
	for _, dir := range []string{work, binDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gitRun(t, root, "init", "--quiet", "--bare", "--initial-branch=trunk", bare)

	raceLine := ""
	if race {
		other := filepath.Join(root, "other")
		raceLine = "git clone --quiet '" + bare + "' '" + other + "' 2>/dev/null\n" +
			"git -C '" + other + "' symbolic-ref HEAD refs/heads/trunk\n" +
			"git -C '" + other + "' -c user.name=Other -c user.email=o@example.com commit --quiet --allow-empty -m 'First from another job'\n" +
			"git -C '" + other + "' push --quiet origin HEAD:refs/heads/trunk\n"
	}
	ghScript := "#!/bin/sh\n" +
		"set -e\n" +
		"if [ \"$1 $2\" = 'repo view' ]; then echo trunk; exit 0; fi\n" +
		"git clone --quiet '" + bare + "' . 2>/dev/null\n" +
		raceLine
	if err := os.WriteFile(filepath.Join(binDir, "gh"), []byte(ghScript), 0o700); err != nil {
		t.Fatal(err)
	}

	scriptPath, err := filepath.Abs(filepath.Join("factory", "scripts", "checkout.sh"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", scriptPath)
	cmd.Dir = work
	cmd.Env = append(os.Environ(),
		"PATH="+binDir+":"+os.Getenv("PATH"),
		"MACHINIST_REPO=owner/repo",
		"MACHINIST_BRANCH=machinist/t_1",
		"MACHINIST_CLONE_RETRY_DELAY=0",
		"GIT_CONFIG_GLOBAL=/dev/null",
	)
	output, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("checkout.sh failed on an empty repository: %v\noutput:\n%s", err, output)
	}
	return bare, work, output
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestCheckoutGivesAnEmptyRepositoryAnInitialCommit(t *testing.T) {
	bare, work, output := emptyRepoCheckout(t, false)
	if !strings.Contains(string(output), "owner/repo was empty; pushed an empty Initial commit to trunk") {
		t.Fatalf("output does not say what it did:\n%s", output)
	}
	if got := gitRun(t, bare, "log", "--format=%s", "trunk"); got != "Initial" {
		t.Fatalf("default branch history = %q, want one Initial commit", got)
	}
	if got := gitRun(t, work, "branch", "--show-current"); got != "machinist/t_1" {
		t.Fatalf("branch = %q, want machinist/t_1", got)
	}
	// The publish step counts the job's commits beyond origin/HEAD.
	if got := gitRun(t, work, "rev-list", "--count", "origin/HEAD..HEAD"); got != "0" {
		t.Fatalf("commits beyond origin/HEAD = %s, want 0", got)
	}
}

func TestCheckoutUsesAnotherJobsFirstCommitOnAnEmptyRepository(t *testing.T) {
	bare, work, _ := emptyRepoCheckout(t, true)
	if got := gitRun(t, bare, "log", "--format=%s", "trunk"); got != "First from another job" {
		t.Fatalf("default branch history = %q, want only the other job's commit", got)
	}
	if got := gitRun(t, work, "log", "--format=%s", "HEAD"); got != "First from another job" {
		t.Fatalf("job branch history = %q, want it to start from the other job's commit", got)
	}
	if got := gitRun(t, work, "rev-list", "--count", "origin/HEAD..HEAD"); got != "0" {
		t.Fatalf("commits beyond origin/HEAD = %s, want 0", got)
	}
}

func TestCheckoutClonesAnAzureDevOpsRepositoryWithGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	bare := filepath.Join(root, "remote.git")
	seed := filepath.Join(root, "seed")
	work := filepath.Join(root, "work")
	binDir := filepath.Join(root, "bin")
	for _, dir := range []string{seed, work, binDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gitRun(t, root, "init", "--quiet", "--bare", "--initial-branch=trunk", bare)
	gitRun(t, seed, "init", "--quiet", "--initial-branch=trunk")
	gitRun(t, seed, "-c", "user.name=S", "-c", "user.email=s@example.com", "commit", "--quiet", "--allow-empty", "-m", "Seed")
	gitRun(t, seed, "push", "--quiet", bare, "HEAD:refs/heads/trunk")
	// Azure DevOps jobs have no gh: any use of it fails the test.
	if err := os.WriteFile(filepath.Join(binDir, "gh"), []byte("#!/bin/sh\necho gh was called >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	scriptPath, err := filepath.Abs(filepath.Join("factory", "scripts", "checkout.sh"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", scriptPath)
	cmd.Dir = work
	cmd.Env = append(os.Environ(),
		"PATH="+binDir+":"+os.Getenv("PATH"),
		"MACHINIST_FORGE=azure-devops",
		"MACHINIST_REPO=dev.azure.com/contoso/P/api",
		"MACHINIST_REPO_URL="+bare,
		"MACHINIST_BRANCH=feature/t_1",
		"MACHINIST_CLONE_RETRY_DELAY=0",
		"GIT_CONFIG_GLOBAL=/dev/null",
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("checkout.sh failed: %v\noutput:\n%s", err, output)
	}
	if got := gitRun(t, work, "branch", "--show-current"); got != "feature/t_1" {
		t.Fatalf("branch = %q, want feature/t_1", got)
	}
	if got := gitRun(t, work, "log", "--format=%s", "HEAD"); got != "Seed" {
		t.Fatalf("history = %q, want the repository's", got)
	}
}
