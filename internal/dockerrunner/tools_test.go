package dockerrunner

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestPrepareToolsCopiesMachinistAndAgentCLIsOnce(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("tools are lent only by a Linux runner")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\necho claude\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	data := t.TempDir()
	stale := filepath.Join(data, "tools", "0000000000000000")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}

	var log bytes.Buffer
	tools, err := PrepareTools(data, []string{"claude", "codex"}, map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH], &log)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tools.Names, []string{"claude", "machinist"}) {
		t.Fatalf("names = %v, want claude and machinist (codex is not installed)", tools.Names)
	}
	body, err := os.ReadFile(filepath.Join(tools.Directory, "claude"))
	if err != nil || string(body) != "#!/bin/sh\necho claude\n" {
		t.Fatalf("claude copy = %q, %v", body, err)
	}
	info, err := os.Stat(filepath.Join(tools.Directory, "machinist"))
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("machinist copy: %v, %v", info, err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an older copy was kept: %v", err)
	}
	if !strings.Contains(log.String(), "lending claude, machinist") {
		t.Fatalf("log = %q", log.String())
	}

	again, err := PrepareTools(data, []string{"claude"}, "", nil)
	if err != nil || again.Directory != tools.Directory {
		t.Fatalf("same files copied again to %s (was %s), %v", again.Directory, tools.Directory, err)
	}
}

func TestPrepareToolsLendsNothingToAnotherArchitecture(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("tools are lent only by a Linux runner")
	}
	other := "aarch64"
	if runtime.GOARCH == "arm64" {
		other = "x86_64"
	}
	var log bytes.Buffer
	tools, err := PrepareTools(t.TempDir(), nil, other, &log)
	if err != nil || len(tools.Names) != 0 {
		t.Fatalf("tools = %+v, %v", tools, err)
	}
	if !strings.Contains(log.String(), "not lending tools") {
		t.Fatalf("log = %q", log.String())
	}
}

func TestToolsAreMountedReadOnlyInJobAndProbeContainers(t *testing.T) {
	tools := Tools{Directory: "/data/tools/abc", Names: []string{"claude", "machinist"}}
	want := []string{
		"-v", "/data/tools/abc/claude:/usr/local/bin/claude:ro",
		"-v", "/data/tools/abc/machinist:/usr/local/bin/machinist:ro",
	}
	c := testConnectorWithTools(tools)
	args, _ := c.BuildRunArgs("machinist-run", RunDirs{Workspace: "/w", Control: "/c", Home: "/h", Tmp: "/t", Exchange: "/e"}, "", "1000:1000")
	if !containsRun(args, want) {
		t.Fatalf("job args %v do not lend %v", args, want)
	}
	if slices.Contains(Tools{}.mounts(), "-v") {
		t.Fatal("no tools should mount nothing")
	}

	var probe []string
	c.runCmd = func(_ context.Context, _ []string, _ int, args ...string) ([]byte, error) {
		probe = args
		return nil, nil
	}
	if _, err := c.ProbeHarnesses(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !containsRun(probe, want) {
		t.Fatalf("probe args %v do not lend %v", probe, want)
	}
}

func TestEnsureImagePullsOnlyAMissingImage(t *testing.T) {
	var calls []string
	present := true
	c := Connector{runCmd: func(_ context.Context, _ []string, _ int, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args[:1], " "))
		if args[0] == "image" && !present {
			return nil, errors.New("No such image")
		}
		return nil, nil
	}}
	if err := c.EnsureImage(t.Context(), "example/job:1"); err != nil || !slices.Equal(calls, []string{"image"}) {
		t.Fatalf("present image: calls = %v, %v", calls, err)
	}
	calls, present = nil, false
	var log bytes.Buffer
	c.Log = &log
	if err := c.EnsureImage(t.Context(), "example/job:1"); err != nil || !slices.Equal(calls, []string{"image", "pull"}) {
		t.Fatalf("missing image: calls = %v, %v", calls, err)
	}
	if !strings.Contains(log.String(), "pulling example/job:1") {
		t.Fatalf("log = %q", log.String())
	}
}

func testConnectorWithTools(tools Tools) Connector {
	c := Connector{Tools: tools, hostEnv: func() []string { return nil }}
	c.Config.Image = "example/runner:1"
	return c
}

// containsRun reports whether want appears in args as one run.
func containsRun(args, want []string) bool {
	for i := 0; i+len(want) <= len(args); i++ {
		if slices.Equal(args[i:i+len(want)], want) {
			return true
		}
	}
	return false
}
