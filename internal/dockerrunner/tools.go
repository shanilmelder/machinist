package dockerrunner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/harness"
)

// toolsDirectory is where lent tools appear in a job's containers. It is on
// the PATH of every image Machinist publishes and of most others, and is where
// the runner images keep their own copies, which the lent ones replace.
const toolsDirectory = "/usr/local/bin"

// Tools are the runner's own machinist and agent CLIs, copied into its data
// directory, which the Docker daemon sees at the same path, and lent to the
// containers a job's steps run in, read-only. A job image then needs only its
// toolchain: it never has to be rebuilt for a new Machinist release, and the
// agent CLIs are always the runner's.
type Tools struct {
	// Directory holds the copies, one file per name.
	Directory string
	// Names are the tools lent, sorted: machinist and each agent CLI the
	// runner has.
	Names []string
}

// mounts are the docker run flags that lend the tools.
func (t Tools) mounts() []string {
	var args []string
	for _, name := range t.Names {
		args = append(args, "-v", filepath.Join(t.Directory, name)+":"+toolsDirectory+"/"+name+":ro")
	}
	return args
}

// PrepareTools copies the runner's machinist and the agent CLIs it has
// (harnesses, or every harness when empty) into dataDirectory/tools, unless a
// copy of the same files is already there, and removes older copies.
// dockerArch is the Docker daemon's architecture as docker info reports it.
// A runner whose binaries cannot run in the daemon's containers, one not on
// Linux or not of the daemon's architecture, lends nothing and says why.
func PrepareTools(dataDirectory string, harnesses []string, dockerArch string, log io.Writer) (Tools, error) {
	if runtime.GOOS != "linux" {
		note(log, "machinist: note: not lending tools to job containers: this runner is not a Linux binary, so job images need their own machinist and agent CLIs")
		return Tools{}, nil
	}
	if arch := goArch(dockerArch); arch != "" && arch != runtime.GOARCH {
		note(log, fmt.Sprintf("machinist: note: not lending tools to job containers: Docker runs %s containers and this runner is %s, so job images need their own machinist and agent CLIs", arch, runtime.GOARCH))
		return Tools{}, nil
	}
	sources, err := toolSources(harnesses)
	if err != nil {
		return Tools{}, err
	}
	names := slices.Sorted(func(yield func(string) bool) {
		for name := range sources {
			if !yield(name) {
				return
			}
		}
	})
	digest := sha256.New()
	for _, name := range names {
		sum, err := fileDigest(sources[name])
		if err != nil {
			return Tools{}, fmt.Errorf("read %s to lend it: %w", name, err)
		}
		fmt.Fprintf(digest, "%s %s\n", name, sum)
	}
	root := filepath.Join(dataDirectory, "tools")
	version := hex.EncodeToString(digest.Sum(nil))[:16]
	directory := filepath.Join(root, version)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return Tools{}, err
	}
	if _, err := os.Stat(directory); errors.Is(err, os.ErrNotExist) {
		if err := copyTools(root, directory, names, sources); err != nil {
			return Tools{}, err
		}
	} else if err != nil {
		return Tools{}, err
	}
	// Only this runner uses its data directory, so older copies are unused.
	if entries, err := os.ReadDir(root); err == nil {
		for _, entry := range entries {
			if entry.Name() != version {
				_ = os.RemoveAll(filepath.Join(root, entry.Name()))
			}
		}
	}
	note(log, "machinist: lending "+strings.Join(names, ", ")+" to job containers")
	return Tools{Directory: directory, Names: names}, nil
}

// toolSources finds machinist (this program) and the agent CLIs on PATH.
func toolSources(harnesses []string) (map[string]string, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find this runner's machinist: %w", err)
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return nil, fmt.Errorf("find this runner's machinist: %w", err)
	}
	sources := map[string]string{"machinist": self}
	if len(harnesses) == 0 {
		harnesses = harness.Names()
	}
	for _, name := range harnesses {
		found, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		if found, err = filepath.EvalSymlinks(found); err == nil {
			sources[name] = found
		}
	}
	return sources, nil
}

// copyTools writes the copies to a temporary directory and renames it into
// place, so a crash never leaves a part copy where a container would find it.
func copyTools(root, directory string, names []string, sources map[string]string) error {
	staging, err := os.MkdirTemp(root, ".copy-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	for _, name := range names {
		if err := copyExecutable(sources[name], filepath.Join(staging, name)); err != nil {
			return fmt.Errorf("copy %s to lend it: %w", name, err)
		}
	}
	// Containers run as another user, which must reach the copies.
	if err := os.Chmod(staging, 0o755); err != nil {
		return err
	}
	return os.Rename(staging, directory)
}

func copyExecutable(source, target string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func fileDigest(name string) (string, error) {
	file, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// goArch is Go's name for an architecture docker info reports, or "" when
// it is unknown.
func goArch(dockerArch string) string {
	switch strings.TrimSpace(dockerArch) {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	}
	return ""
}

func note(log io.Writer, line string) {
	if log != nil {
		fmt.Fprintln(log, line)
	}
}

// Architecture is the Docker daemon's architecture, as docker info reports it.
func (c Connector) Architecture(ctx context.Context) (string, error) {
	checkCtx, cancel := context.WithTimeout(ctx, runtimeCheckTimeout)
	defer cancel()
	out, err := c.command(checkCtx, nil, 1<<10, "info", "--format", "{{.Architecture}}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// pullFirst pulls image before a container runs in it, if the daemon does
// not have it. A pull that fails is only a warning: docker run tries again and
// says why it cannot.
func (c Connector) pullFirst(ctx context.Context, image string) {
	if err := c.EnsureImage(ctx, image); err != nil && ctx.Err() == nil {
		note(c.Log, "machinist: warning: "+err.Error())
	}
}

// EnsureImage pulls image when the daemon does not have it yet, saying so in
// the runner's log, so the first job in a new image shows why it waits and a
// pull that fails says which image.
func (c Connector) EnsureImage(ctx context.Context, image string) error {
	if image == "" {
		return nil
	}
	if _, err := c.command(ctx, nil, 1<<10, "image", "inspect", "--format", "{{.Id}}", image); err == nil {
		return nil
	}
	note(c.Log, "machinist: pulling "+image)
	started := time.Now()
	if _, err := c.command(ctx, nil, 1<<10, "pull", "--quiet", image); err != nil {
		return fmt.Errorf("pull %s: %w", image, err)
	}
	note(c.Log, fmt.Sprintf("machinist: pulled %s in %s", image, time.Since(started).Round(time.Second)))
	return nil
}
