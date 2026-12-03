package examples

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// worktreeRig is a "GitHub" repository on disk, reached through the same
// https://github.com/<repo>.git URL a real step fetches, and a runner cache.
type worktreeRig struct {
	t      *testing.T
	remote string
	cache  string
	bin    string
	script string
}

func newWorktreeRig(t *testing.T, empty bool) *worktreeRig {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	rig := &worktreeRig{t: t, remote: filepath.Join(t.TempDir(), "repo.git"), cache: t.TempDir(), bin: t.TempDir()}
	rig.git("", "init", "--quiet", "--bare", "--initial-branch=main", rig.remote)
	if !empty {
		seed := t.TempDir()
		rig.git(seed, "init", "--quiet", "--initial-branch=main")
		rig.commit(seed, "README.md", "hello\n")
		rig.git(seed, "push", "--quiet", rig.remote, "main")
		rig.git(seed, "push", "--quiet", rig.remote, "main:develop")
	}
	// checkout.sh is what the script falls back to; this one only says so.
	fallback := "#!/bin/sh\necho fallback > checkout.txt\n"
	if err := os.WriteFile(filepath.Join(rig.bin, "checkout.sh"), []byte(fallback), 0o700); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs(filepath.Join("factory", "scripts", "checkout-worktree.sh"))
	if err != nil {
		t.Fatal(err)
	}
	// gh repo clone REPO DIR -- FLAGS clones the repository on disk, and
	// counts clones, so a test can see the copy is cloned only once.
	gh := "#!/bin/sh\n[ \"$1 $2\" = \"repo clone\" ] || exit 1\ntarget=$4\nshift 5\necho x >> '" + filepath.Join(rig.bin, "clones") + "'\nexec git clone \"$@\" '" + rig.remote + "' \"$target\"\n"
	if err := os.WriteFile(filepath.Join(rig.bin, "gh"), []byte(gh), 0o700); err != nil {
		t.Fatal(err)
	}
	rig.script = script
	return rig
}

func (r *worktreeRig) env(extra ...string) []string {
	return append(os.Environ(), append([]string{
		"PATH=" + r.bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=url." + r.remote + ".insteadOf",
		"GIT_CONFIG_VALUE_0=https://github.com/owner/repo.git",
		"MACHINIST_REPO=owner/repo",
		"MACHINIST_CLONE_RETRY_DELAY=0",
	}, extra...)...)
}

func (r *worktreeRig) git(dir string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = r.env()
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *worktreeRig) commit(dir, file, body string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o600); err != nil {
		r.t.Fatal(err)
	}
	r.git(dir, "add", file)
	r.git(dir, "commit", "--quiet", "-m", "change "+file)
}

// checkout runs the script in a fresh workspace, as a new run of a job does.
func (r *worktreeRig) checkout(branch string, extra ...string) (string, string, error) {
	r.t.Helper()
	work := r.t.TempDir()
	cmd := exec.Command("/bin/sh", r.script)
	cmd.Dir = work
	cmd.Env = r.env(append([]string{"MACHINIST_BRANCH=" + branch, "MACHINIST_CACHE_DIR=" + r.cache}, extra...)...)
	out, err := cmd.CombinedOutput()
	return work, string(out), err
}

func TestWorktreeCheckoutSharesOneCopyOfTheRepository(t *testing.T) {
	rig := newWorktreeRig(t, false)

	first, out, err := rig.checkout("feature/add-dark-mode-aaaaaa")
	if err != nil {
		t.Fatalf("first checkout: %v\n%s", err, out)
	}
	if got := rig.git(first, "branch", "--show-current"); got != "feature/add-dark-mode-aaaaaa" {
		t.Fatalf("branch = %q", got)
	}
	if body, _ := os.ReadFile(filepath.Join(first, "README.md")); string(body) != "hello\n" {
		t.Fatalf("README.md = %q", body)
	}
	if _, err := os.Stat(filepath.Join(rig.cache, "git", "owner", "repo.git")); err != nil {
		t.Fatalf("no cached copy: %v", err)
	}
	// What the publish step needs: the base to count commits from, and a
	// commit that lands in the cached copy.
	if got := rig.git(first, "rev-list", "--count", "origin/HEAD..HEAD"); got != "0" {
		t.Fatalf("ahead of origin/HEAD = %s", got)
	}
	rig.commit(first, "dark.css", "body { background: black }\n")
	rig.git(first, "push", "--quiet", "origin", "HEAD:refs/heads/feature/add-dark-mode-aaaaaa")

	// Someone merges to main. The next job, on another branch, fetches only
	// that, sharing the copy while the first job's worktree is still there.
	upstream := t.TempDir()
	rig.git(upstream, "clone", "--quiet", rig.remote, ".")
	rig.commit(upstream, "NEWS.md", "news\n")
	rig.git(upstream, "push", "--quiet", "origin", "main")
	second, out, err := rig.checkout("bug-fix/login-crash-bbbbbb")
	if err != nil {
		t.Fatalf("second checkout: %v\n%s", err, out)
	}
	if clones, _ := os.ReadFile(filepath.Join(rig.bin, "clones")); string(clones) != "x\n" {
		t.Fatalf("the repository was cloned %d times, want once", strings.Count(string(clones), "x"))
	}
	if _, err := os.Stat(filepath.Join(second, "NEWS.md")); err != nil {
		t.Fatalf("second job is not on the latest main: %v", err)
	}
	if _, err := os.Stat(filepath.Join(second, "dark.css")); err == nil {
		t.Fatal("second job sees the first job's work")
	}

	// The first job runs again after its workspace was deleted: it goes on
	// from what it pushed.
	if err := os.RemoveAll(first); err != nil {
		t.Fatal(err)
	}
	again, out, err := rig.checkout("feature/add-dark-mode-aaaaaa")
	if err != nil {
		t.Fatalf("rerun checkout: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(again, "dark.css")); err != nil {
		t.Fatalf("rerun lost the pushed work: %v\n%s", err, out)
	}
	if got := rig.git(again, "rev-parse", "--abbrev-ref", "@{upstream}"); got != "origin/feature/add-dark-mode-aaaaaa" {
		t.Fatalf("upstream = %q", got)
	}
}

func TestWorktreeCheckoutStartsFromTheBaseBranch(t *testing.T) {
	rig := newWorktreeRig(t, false)
	work, out, err := rig.checkout("feature/x-cccccc", "MACHINIST_BASE_BRANCH=develop")
	if err != nil {
		t.Fatalf("checkout: %v\n%s", err, out)
	}
	if got, want := rig.git(work, "rev-parse", "HEAD"), rig.git(work, "rev-parse", "origin/develop"); got != want {
		t.Fatalf("HEAD = %s, want origin/develop %s", got, want)
	}
	if _, out, err := rig.checkout("feature/y-dddddd", "MACHINIST_BASE_BRANCH=nope"); err == nil || !strings.Contains(out, "target base branch 'nope' does not exist") {
		t.Fatalf("missing base branch: err = %v\n%s", err, out)
	}
}

func TestWorktreeCheckoutFallsBackToAClone(t *testing.T) {
	// No cache: a sandboxed runner keeps nothing between jobs.
	rig := newWorktreeRig(t, false)
	work := t.TempDir()
	cmd := exec.Command("/bin/sh", rig.script)
	cmd.Dir = work
	cmd.Env = rig.env("MACHINIST_BRANCH=feature/z-eeeeee", "MACHINIST_CACHE_DIR=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("checkout: %v\n%s", err, out)
	}
	if body, _ := os.ReadFile(filepath.Join(work, "checkout.txt")); string(body) != "fallback\n" {
		t.Fatal("did not fall back to checkout.sh without a cache")
	}

	// An empty repository needs checkout.sh's first commit.
	empty := newWorktreeRig(t, true)
	work, out, err := empty.checkout("feature/first-ffffff")
	if err != nil {
		t.Fatalf("checkout: %v\n%s", err, out)
	}
	if body, _ := os.ReadFile(filepath.Join(work, "checkout.txt")); string(body) != "fallback\n" {
		t.Fatalf("did not fall back to checkout.sh for an empty repository\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(empty.cache, "git", "owner", "repo.git.lock")); err == nil {
		t.Fatal("the lock was left behind")
	}
}
