// Package harness runs a coding agent, such as Claude Code, Codex, Pi or agy, inside
// a step. Each harness builds the agent's command and turns its machine
// output into lines a person can follow while a run is going: one line per
// message or action, and a summary at the end. Any line a harness does not
// know passes through unchanged.
package harness

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/protocol"
)

// ActionPrefix starts every line that names an action the agent took. The web
// app shows the latest one as what a running job is doing now.
const ActionPrefix = "▸ "

// maxLine bounds a line of agent output. A tool result can hold a whole file.
const maxLine = 16 << 20

// Usage is what a run reported spending. Tokens counts input, output and
// cache tokens together.
type Usage struct {
	Tokens int64   `json:"tokens"`
	Cost   float64 `json:"cost"`
	// CostUnknown is true when an agent spent tokens but its harness reports
	// no cost, so Cost leaves part of the spend out.
	CostUnknown bool `json:"cost_unknown,omitempty"`
	// Model is the model the harness said it started with. It fills in the
	// model of an agent that left the choice to its harness.
	Model string `json:"-"`
	// Agents are the agents the step ran, in order.
	Agents []protocol.Agent `json:"agents,omitempty"`
}

// Request is one agent turn: the instructions, the task and the model.
type Request struct {
	// System is the agent's instructions: Machinist's rules and the agent
	// file's prompt.
	System string
	// Prompt is the job's prompt, which other people wrote.
	Prompt string
	// Model is the model to ask for. Empty means the harness's default.
	Model string
	// Tools are the built-in tools the agent may use. None means the
	// harness's default set. Only a harness in accessHarnesses reads it.
	Tools []string
	// MCPConfig is the file that holds the agent's MCP servers, or empty
	// when it has none. Only a harness in accessHarnesses reads it.
	MCPConfig string
	// AllowedTools, when set, are the only tools the agent may use, as allow
	// rules, and anything else is refused instead of allowed. It is set when
	// the agent may use only some tools of an MCP server.
	AllowedTools []string
}

// Harness is one coding agent's command line.
type Harness interface {
	Name() string
	// Command is the agent's argv and what to send on its stdin.
	Command(Request) (args []string, stdin string)
	// Format copies the agent's output from r to w as readable lines, and
	// returns the usage it reported, if any.
	Format(r io.Reader, w io.Writer, cwd string) (*Usage, error)
}

var harnesses = map[string]Harness{"agy": Agy{}, "claude": Claude{}, "codex": Codex{}, "pi": Pi{}}

// Find returns the harness with a name.
func Find(name string) (Harness, bool) {
	found, ok := harnesses[name]
	return found, ok
}

// Installed lists the harnesses whose program lookPath finds, sorted. Each
// harness's program has the harness's name.
func Installed(lookPath func(string) (string, error)) []string {
	installed := []string{}
	for _, name := range Names() {
		if _, err := lookPath(name); err == nil {
			installed = append(installed, name)
		}
	}
	return installed
}

// Names lists the harnesses Machinist knows, sorted.
func Names() []string {
	names := make([]string, 0, len(harnesses))
	for name := range harnesses {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// eachLine calls handle for each line of r, and copies a line it does not
// handle to w. handle returns the lines to write and whether it knew the line.
// Links to files in cwd, in the lines handle writes, become paths in cwd.
func eachLine(r io.Reader, w io.Writer, cwd string, handle func(line string) ([]string, bool)) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64<<10), maxLine)
	for scanner.Scan() {
		line := scanner.Text()
		out, known := handle(line)
		if !known {
			out = []string{line}
		} else {
			for i, text := range out {
				out[i] = unlinkFiles(cwd, text)
			}
		}
		for _, text := range out {
			if _, err := fmt.Fprintln(w, text); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}

func firstLine(text string, limit int) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	runes := []rune(line)
	if len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return line
}

// relative shortens a path inside cwd.
func relative(cwd, file string) string {
	if rel, err := filepath.Rel(cwd, file); err == nil && cwd != "" && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return file
}

// fileLink finds a file:// URL. It ends at a space or at a character that
// closes a link in Markdown, HTML or quotes.
var fileLink = regexp.MustCompile("file://[^\\s()<>\\[\\]\"'`]+")

// unlinkFiles turns file:// links to files in cwd into paths in cwd, as an
// agent's links point at the runner's workspace, which a reader of the log
// cannot open. Other links, and file:// inside another URL, stay as they are.
func unlinkFiles(cwd, text string) string {
	cwd = filepath.Clean(cwd)
	if cwd == "." || cwd == "/" || !strings.Contains(text, "file://") {
		return text
	}
	var out strings.Builder
	last := 0
	for _, at := range fileLink.FindAllStringIndex(text, -1) {
		start, end := at[0], at[1]
		if start > 0 && !isLinkBoundary(text[start-1]) {
			continue
		}
		// Punctuation that ends a sentence is not part of the path.
		link := strings.TrimRight(text[start:end], ".,;:!?")
		file := strings.TrimPrefix(link, "file://")
		var path string
		switch {
		case file == cwd:
			path = "."
		case strings.HasPrefix(file, cwd+"/"):
			// A link to the workspace itself may end with slashes.
			if path = strings.TrimLeft(strings.TrimPrefix(file, cwd+"/"), "/"); path == "" {
				path = "."
			}
		default:
			continue
		}
		out.WriteString(text[last:start])
		out.WriteString(path)
		last = start + len(link)
	}
	out.WriteString(text[last:])
	return out.String()
}

// isLinkBoundary says whether a link can start after b: a space or
// punctuation that opens a link, not a letter or a slash of another URL.
func isLinkBoundary(b byte) bool {
	return strings.IndexByte(" \t\n([<\"'`*_", b) >= 0
}

// UsageFile is where Run leaves the usage, in the run's control directory.
// The runner reads it after the step and adds it to the step's result.
const UsageFile = "usage.json"

// UsagePath is where an agent in a step records its usage: MACHINIST_USAGE
// when the runner set it, which it does for each branch of a parallel group,
// or UsageFile in the control directory.
func UsagePath(control string) string {
	if path := strings.TrimSpace(os.Getenv("MACHINIST_USAGE")); path != "" {
		return path
	}
	return filepath.Join(control, UsageFile)
}

// NoSlot is the slot of usage that belongs to no recorded agent, such as an
// agent run with machinist agent-log. Its model goes to the last agent recorded.
const NoSlot = -1

// addUsage adds usage to what earlier agents in the same step left at path,
// so a step that runs two agents reports both. The model the harness reported
// goes to the agent in slot, the one RecordAgent returned for it, when that
// agent named none.
func addUsage(path string, slot int, usage Usage) {
	defer lockUsage(path)()
	earlier := readUsage(path)
	earlier.Tokens += usage.Tokens
	earlier.Cost += usage.Cost
	earlier.CostUnknown = earlier.CostUnknown || usage.CostUnknown
	if slot == NoSlot {
		slot = len(earlier.Agents) - 1
	}
	if usage.Model != "" && slot >= 0 && slot < len(earlier.Agents) && earlier.Agents[slot].Model == "" {
		earlier.Agents[slot].Model = usage.Model
	}
	writeUsage(path, earlier)
}

// RecordAgent adds the agent about to run to the step's usage file, before it
// starts, so a step shows what ran it even when the agent fails or reports no
// usage. A step that runs two agents lists both. It returns the agent's slot,
// for Run.
func RecordAgent(path string, agent protocol.Agent) int {
	defer lockUsage(path)()
	usage := readUsage(path)
	usage.Agents = append(usage.Agents, agent)
	writeUsage(path, usage)
	return len(usage.Agents) - 1
}

// How long to wait for the usage file's lock, and when a lock is old enough
// that the process holding it must have died. Holding it takes microseconds.
const (
	usageLockWait  = 15 * time.Second
	usageLockStale = 10 * time.Second
)

// lockUsage takes the usage file's lock and returns the function that frees
// it. Agents a step runs side by side are separate processes that each read,
// change and write the file, so without the lock one would lose the other's
// usage. Past usageLockWait it gives up and records without the lock, since
// losing a race is better than losing the usage.
func lockUsage(path string) func() {
	lock := path + ".lock"
	deadline := time.Now().Add(usageLockWait)
	for {
		file, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = file.Close()
			return func() { _ = os.Remove(lock) }
		}
		if !errors.Is(err, fs.ErrExist) || time.Now().After(deadline) {
			return func() {}
		}
		if info, err := os.Stat(lock); err == nil && time.Since(info.ModTime()) > usageLockStale {
			_ = os.Remove(lock)
			continue
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// withModel notes the model a harness started with on its usage, making the
// usage when the agent stopped before reporting any.
func withModel(usage *Usage, model string) *Usage {
	if model == "" {
		return usage
	}
	if usage == nil {
		usage = &Usage{}
	}
	usage.Model = model
	return usage
}

func readUsage(path string) Usage {
	var usage Usage
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &usage)
	}
	return usage
}

func writeUsage(path string, usage Usage) {
	if data, err := json.Marshal(usage); err == nil {
		_ = os.WriteFile(path, data, 0o600)
	}
}

// Formatter turns an agent's output into readable lines.
type Formatter func(r io.Reader, w io.Writer, cwd string) (*Usage, error)

// Run starts command with stdin, formats its stdout onto stdout, and passes
// its stderr through. It adds the reported usage to usagePath, when the agent
// reported any and usagePath is set, crediting the model to the agent in slot
// (from RecordAgent, or NoSlot), and returns the command's exit code.
func Run(ctx context.Context, format Formatter, command []string, stdin io.Reader, stdout, stderr io.Writer, usagePath string, slot int) (int, error) {
	if len(command) == 0 {
		return 2, errors.New("name the agent command after --")
	}
	process := exec.CommandContext(ctx, command[0], command[1:]...)
	process.Stdin = stdin
	process.Stderr = stderr
	output, err := process.StdoutPipe()
	if err != nil {
		return 1, err
	}
	if err := process.Start(); err != nil {
		return 127, err
	}
	cwd, _ := os.Getwd()
	usage, formatErr := format(output, stdout, cwd)
	if formatErr != nil {
		_, _ = io.Copy(io.Discard, output)
	}
	waitErr := process.Wait()
	if usage != nil && usagePath != "" {
		addUsage(usagePath, slot, *usage)
	}
	var exit *exec.ExitError
	if errors.As(waitErr, &exit) {
		return exit.ExitCode(), nil
	}
	if waitErr != nil {
		return 1, waitErr
	}
	if formatErr != nil {
		return 1, formatErr
	}
	return 0, nil
}
