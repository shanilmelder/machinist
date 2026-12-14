package runner

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
)

// A resumed run finds the kept paths as the failed run left them, and the
// rest of the control directory as its own steps made it.
func TestCheckpointKeepsPathsAcrossResume(t *testing.T) {
	bare := initBareRemote(t)
	checkout := checkoutScript(bare) + ` && rm -rf "$MACHINIST_DIR/orch" && mkdir -p "$MACHINIST_DIR/orch/tasks" && echo fresh > "$MACHINIST_DIR/orch/tasks/plan.md"`
	req1 := stepsRequest(
		Step{Name: "checkout", Run: checkout},
		Step{Name: "plan", Run: `
mkdir -p "$MACHINIST_DIR/orch/briefs/deep" "$MACHINIST_DIR/notes"
printf 'Build it.\n' > "$MACHINIST_DIR/orch/briefs/implement.md"
printf 'nested\n' > "$MACHINIST_DIR/orch/briefs/deep/x.md"
printf '#!/bin/sh\necho checks\n' > "$MACHINIST_DIR/orch/check.sh"
chmod 700 "$MACHINIST_DIR/orch/check.sh"
printf 'old plan\n' > "$MACHINIST_DIR/orch/tasks/plan.md"
ln -s /etc/hostname "$MACHINIST_DIR/orch/leak"
printf 'not kept\n' > "$MACHINIST_DIR/notes/a.md"
`},
		Step{Name: "implement", Run: `exit 1`},
	)
	req1.Keep = []string{"orch", "missing"}
	res1, _ := run(t, req1)
	if res1.State != StateFailed || res1.FailedStep != "implement" {
		t.Fatalf("res1 = %+v", res1)
	}
	if res1.Checkpoint == nil || len(res1.Checkpoint.Kept) == 0 {
		t.Fatalf("expected kept files in the checkpoint, got %+v", res1.Checkpoint)
	}

	req2 := stepsRequest(
		Step{Name: "checkout", Run: checkout},
		Step{Name: "plan", Run: `exit 99`},
		Step{Name: "implement", Run: `
grep -qx 'Build it.' "$MACHINIST_DIR/orch/briefs/implement.md"
grep -qx nested "$MACHINIST_DIR/orch/briefs/deep/x.md"
test -x "$MACHINIST_DIR/orch/check.sh"
grep -qx 'old plan' "$MACHINIST_DIR/orch/tasks/plan.md"
test ! -e "$MACHINIST_DIR/orch/leak"
test ! -e "$MACHINIST_DIR/notes/a.md"
`},
	)
	req2.Keep = []string{"orch"}
	req2.ResumeFromStep = "implement"
	req2.Checkpoint = res1.Checkpoint
	res2, _ := run(t, req2)
	if res2.State != StateSucceeded {
		t.Fatalf("res2 = %+v", res2)
	}
}

// A gate's checkpoint keeps the paths too, so the steps after an approval
// find them.
func TestGateCheckpointKeepsPaths(t *testing.T) {
	bare := initBareRemote(t)
	req := stepsRequest(
		Step{Name: "checkout", Run: checkoutScript(bare)},
		Step{Name: "plan", Run: `mkdir -p "$MACHINIST_DIR/orch" && echo plan > "$MACHINIST_DIR/orch/plan.md"`},
		Step{Name: "approve", Gate: &Gate{Message: "Go on?"}},
		Step{Name: "build", Run: `true`},
	)
	req.Keep = []string{"orch"}
	res, _ := run(t, req)
	if res.State != StateWaiting || res.Checkpoint == nil {
		t.Fatalf("res = %+v", res)
	}
	dir := t.TempDir()
	if files, err := unpackKept(dir, res.Checkpoint.Kept); err != nil || files != 1 {
		t.Fatalf("unpack = %d, %v", files, err)
	}
	if body, err := os.ReadFile(filepath.Join(dir, "orch", "plan.md")); err != nil || string(body) != "plan\n" {
		t.Fatalf("plan.md = %q, %v", body, err)
	}
}

func TestPackKeptLeavesOutWhatIsNotThere(t *testing.T) {
	control := t.TempDir()
	if kept, err := packKept(control, nil); err != nil || kept != nil {
		t.Fatalf("no keep = %v, %v", kept, err)
	}
	if kept, err := packKept(control, []string{"orch"}); err != nil || kept != nil {
		t.Fatalf("missing path = %v, %v", kept, err)
	}
	// A kept path that is itself a symlink is never followed.
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(control, "orch")); err != nil {
		t.Fatal(err)
	}
	if kept, err := packKept(control, []string{"orch"}); err != nil || kept != nil {
		t.Fatalf("symlinked path = %v, %v", kept, err)
	}
	if _, err := packKept(control, []string{"../x"}); err == nil {
		t.Fatal("packKept took a path out of the control directory")
	}
	if _, err := packKept(control, []string{"scripts"}); err == nil {
		t.Fatal("packKept took a path the runner writes")
	}
}

func TestPackKeptRespectsMaxPatchBytes(t *testing.T) {
	control := t.TempDir()
	if err := os.MkdirAll(filepath.Join(control, "orch"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Random bytes do not compress, so the archive is over the limit.
	noise := make([]byte, protocol.MaxPatchBytes+1024)
	if _, err := rand.Read(noise); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(control, "orch", "noise.bin"), noise, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := packKept(control, []string{"orch"}); !errors.Is(err, errCheckpointTooLarge) {
		t.Fatalf("err = %v, want errCheckpointTooLarge", err)
	}
	_, err := captureCheckpoint(Workspace{Directory: t.TempDir(), Control: control, Environment: []string{"PATH=" + os.Getenv("PATH")}}, "machinist/t_1", "", "review", []string{"orch"})
	if !errors.Is(err, errCheckpointTooLarge) || !strings.Contains(err.Error(), "orch") {
		t.Fatalf("captureCheckpoint err = %v", err)
	}
}

// keptArchive packs entries as given, for archives packKept would never make.
func keptArchive(t *testing.T, entries ...tar.Header) []byte {
	t.Helper()
	var out bytes.Buffer
	zipped := gzip.NewWriter(&out)
	archive := tar.NewWriter(zipped)
	for _, header := range entries {
		body := []byte("data")
		if header.Typeflag == 0 {
			header.Typeflag = tar.TypeReg
		}
		if header.Typeflag == tar.TypeReg {
			header.Size = int64(len(body))
		}
		header.Mode = 0o600
		if err := archive.WriteHeader(&header); err != nil {
			t.Fatal(err)
		}
		if header.Typeflag == tar.TypeReg {
			if _, err := archive.Write(body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zipped.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestUnpackKeptRefusesUnsafeEntries(t *testing.T) {
	for name, header := range map[string]tar.Header{
		"absolute":       {Name: "/etc/machinist-test"},
		"parent":         {Name: "../escape.md"},
		"nested parent":  {Name: "orch/../../escape.md"},
		"unclean":        {Name: "orch//x.md"},
		"dot":            {Name: "./orch/x.md"},
		"backslash":      {Name: `orch\..\..\x.md`},
		"runner script":  {Name: "scripts/checkout.sh"},
		"runner steps":   {Name: "steps.json"},
		"symlink":        {Name: "orch/link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		"hard link":      {Name: "orch/hard", Typeflag: tar.TypeLink, Linkname: "orch/x.md"},
		"directory only": {Name: "orch/", Typeflag: tar.TypeDir},
	} {
		t.Run(name, func(t *testing.T) {
			control := t.TempDir()
			if _, err := unpackKept(control, keptArchive(t, header)); err == nil {
				t.Fatalf("unpackKept took %q", header.Name)
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(control), "escape.md")); err == nil {
				t.Fatal("a file was written outside the control directory")
			}
		})
	}
}

// A symlink a step left in the control directory never carries a restored
// file out of it.
func TestUnpackKeptNeverWritesThroughSymlinks(t *testing.T) {
	control, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(control, "orch")); err != nil {
		t.Fatal(err)
	}
	if _, err := unpackKept(control, keptArchive(t, tar.Header{Name: "orch/x.md"})); err == nil {
		t.Fatal("unpackKept wrote through a symlinked directory")
	}
	if _, err := os.Stat(filepath.Join(outside, "x.md")); err == nil {
		t.Fatal("a file was written outside the control directory")
	}

	// A symlinked file in the way is replaced, not written through.
	control = t.TempDir()
	target := filepath.Join(outside, "target.md")
	if err := os.WriteFile(target, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(control, "orch"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(control, "orch", "x.md")); err != nil {
		t.Fatal(err)
	}
	if files, err := unpackKept(control, keptArchive(t, tar.Header{Name: "orch/x.md"})); err != nil || files != 1 {
		t.Fatalf("unpack = %d, %v", files, err)
	}
	if body, _ := os.ReadFile(target); string(body) != "keep me" {
		t.Fatalf("target = %q, written through the symlink", body)
	}
	if info, err := os.Lstat(filepath.Join(control, "orch", "x.md")); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("orch/x.md = %v, %v", info, err)
	}
}

func TestUnpackKeptRefusesGarbage(t *testing.T) {
	if _, err := unpackKept(t.TempDir(), []byte("not a gzip")); err == nil {
		t.Fatal("unpackKept took garbage")
	}
}

func TestCheckpointSizeCountsKept(t *testing.T) {
	cp := &protocol.Checkpoint{FailedStep: "x", Kept: make([]byte, 100)}
	if cp.SizeBytes() != 101 {
		t.Fatalf("SizeBytes = %d", cp.SizeBytes())
	}
}
