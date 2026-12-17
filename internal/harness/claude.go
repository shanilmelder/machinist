package harness

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
)

// Claude runs Claude Code headless and reads its stream-json output.
type Claude struct{}

func (Claude) Name() string { return "claude" }

func (Claude) Command(request Request) ([]string, string) {
	// Claude reads only the repository's own settings, and no MCP server but
	// the agent's, so a run on a login does not pick up the user's settings,
	// plugins or connectors, and a repository cannot add servers.
	// An agent that may use only some of a server's tools runs in don't-ask
	// mode, which refuses every tool its allow rules do not name. Bypassing
	// permission checks would allow them all.
	permissions := []string{"--dangerously-skip-permissions"}
	if request.AllowedTools != nil {
		permissions = []string{"--permission-mode", "dontAsk", "--allowedTools", strings.Join(request.AllowedTools, ",")}
	}
	// Partial messages let Format say the model is still at work during a
	// long turn, such as writing a large file in one tool call, which would
	// otherwise print nothing until it ends and look like a hung step.
	args := append([]string{"claude", "--print", "--verbose", "--output-format", "stream-json", "--include-partial-messages"}, permissions...)
	args = append(args, "--setting-sources", "project", "--strict-mcp-config", "--append-system-prompt", request.System)
	if request.Model != "" {
		args = append(args, "--model", request.Model)
	}
	if len(request.Tools) > 0 {
		args = append(args, "--tools", strings.Join(request.Tools, ","))
	}
	if request.MCPConfig != "" {
		args = append(args, "--mcp-config", request.MCPConfig)
	}
	return args, request.Prompt
}

func (Claude) Format(r io.Reader, w io.Writer, cwd string) (*Usage, error) { return Format(r, w, cwd) }

// claudeEvents are the event types Claude Code's stream-json writes. A JSON
// line of any other type is not Claude Code's, so it passes through.
var claudeEvents = map[string]bool{"system": true, "assistant": true, "user": true, "result": true, "rate_limit_event": true, "stream_event": true}

type event struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	Model   string `json:"model"`
	Message struct {
		Content []block `json:"content"`
	} `json:"message"`
	IsError    bool    `json:"is_error"`
	NumTurns   int     `json:"num_turns"`
	DurationMS int64   `json:"duration_ms"`
	TotalCost  float64 `json:"total_cost_usd"`
	Usage      struct {
		Input         int64 `json:"input_tokens"`
		Output        int64 `json:"output_tokens"`
		CacheCreation int64 `json:"cache_creation_input_tokens"`
		CacheRead     int64 `json:"cache_read_input_tokens"`
	} `json:"usage"`
	RateLimit struct {
		Status      string  `json:"status"`
		ResetsAt    int64   `json:"resetsAt"`
		Type        string  `json:"rateLimitType"`
		Utilization float64 `json:"utilization"`
	} `json:"rate_limit_info"`
	Stream streamEvent `json:"event"`
}

// streamEvent is one piece of a message as the model writes it, which Claude
// Code passes on with --include-partial-messages.
type streamEvent struct {
	Type         string `json:"type"`
	ContentBlock struct {
		Type string `json:"type"`
		Name string `json:"name"`
	} `json:"content_block"`
	Delta struct {
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		PartialJSON string `json:"partial_json"`
	} `json:"delta"`
}

type block struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Name    string          `json:"name"`
	Input   map[string]any  `json:"input"`
	Content json.RawMessage `json:"content"`
	IsError bool            `json:"is_error"`
}

// Format copies Claude Code's stream-json output from r to w as readable
// lines. cwd shortens file paths in actions.
func Format(r io.Reader, w io.Writer, cwd string) (*Usage, error) {
	return formatClaude(r, w, cwd, time.Now)
}

func formatClaude(r io.Reader, w io.Writer, cwd string, now func() time.Time) (*Usage, error) {
	var usage *Usage
	var model string
	turn := turnProgress{now: now, cwd: cwd}
	err := eachLine(r, w, cwd, func(line string) ([]string, bool) {
		var parsed event
		if json.Unmarshal([]byte(line), &parsed) != nil || !claudeEvents[parsed.Type] {
			return nil, false
		}
		if parsed.Type == "stream_event" {
			return turn.update(parsed.Stream), true
		}
		if parsed.Type == "system" && parsed.Subtype == "init" && parsed.Model != "" {
			model = parsed.Model
		}
		if parsed.Type == "result" {
			u := parsed.Usage
			usage = &Usage{Tokens: u.Input + u.Output + u.CacheCreation + u.CacheRead, Cost: parsed.TotalCost}
		}
		return describe(parsed, cwd), true
	})
	return withModel(usage, model), err
}

func describe(e event, cwd string) []string {
	switch e.Type {
	case "system":
		if e.Subtype == "init" && e.Model != "" {
			return []string{"Claude Code started with " + e.Model}
		}
	case "assistant":
		var lines []string
		for _, b := range e.Message.Content {
			switch b.Type {
			case "text":
				if text := strings.TrimSpace(b.Text); text != "" {
					lines = append(lines, text)
				}
			case "tool_use":
				lines = append(lines, ActionPrefix+action(b, cwd))
			}
		}
		return lines
	case "user":
		var lines []string
		for _, b := range e.Message.Content {
			if b.Type == "tool_result" && b.IsError {
				lines = append(lines, "  failed: "+firstLine(resultText(b.Content), 200))
			}
		}
		return lines
	case "rate_limit_event":
		return rateLimit(e)
	case "result":
		summary := fmt.Sprintf("Finished after %d turns in %s", e.NumTurns, (time.Duration(e.DurationMS) * time.Millisecond).Round(time.Second))
		if e.TotalCost > 0 {
			summary += fmt.Sprintf(", $%.2f", e.TotalCost)
		}
		if e.IsError {
			summary = "Stopped (" + e.Subtype + ") after " + strings.TrimPrefix(summary, "Finished after ")
		}
		return []string{summary}
	}
	return nil
}

// progressEvery is how often a turn still being written is reported: well
// inside a step's idle timeout, which is 15 minutes unless the step sets one.
const progressEvery = time.Minute

// toolInputPeek is how much of a tool call's input is kept to name what the
// call is about: its file path or command come first.
const toolInputPeek = 4 << 10

var inputField = regexp.MustCompile(`"(file_path|notebook_path|command|pattern|url|query|description)"\s*:\s*"((?:[^"\\]|\\.)*)"`)

// turnProgress follows the message the model is writing and, once a minute,
// says what it is writing and how far it has got. Without it a long turn
// prints nothing until it ends.
type turnProgress struct {
	now     func() time.Time
	cwd     string
	started time.Time
	noticed time.Time
	written int
	block   string
	tool    string
	input   []byte
}

func (t *turnProgress) update(e streamEvent) []string {
	switch e.Type {
	case "message_start":
		t.started, t.noticed, t.written = t.now(), t.now(), 0
		t.block = ""
	case "content_block_start":
		t.block, t.tool, t.input = e.ContentBlock.Type, e.ContentBlock.Name, t.input[:0]
	case "content_block_delta":
		if t.started.IsZero() {
			t.started, t.noticed = t.now(), t.now()
		}
		t.written += len(e.Delta.Text) + len(e.Delta.Thinking) + len(e.Delta.PartialJSON)
		if t.block == "tool_use" && len(t.input) < toolInputPeek {
			t.input = append(t.input, e.Delta.PartialJSON...)
		}
		if now := t.now(); now.Sub(t.noticed) >= progressEvery {
			t.noticed = now
			return []string{t.describe(now)}
		}
	}
	return nil
}

func (t *turnProgress) describe(now time.Time) string {
	var doing string
	switch t.block {
	case "thinking", "redacted_thinking":
		doing = "thinking"
	case "tool_use":
		doing = "preparing: " + action(block{Name: t.tool, Input: t.peekInput()}, t.cwd)
	default:
		doing = "writing"
	}
	so := (now.Sub(t.started)).Round(time.Second).String() + " so far"
	if t.written > 0 {
		so = fmt.Sprintf("%s characters, %s", thousands(t.written), so)
	}
	return fmt.Sprintf("Still %s (%s)", doing, so)
}

// peekInput reads the fields that name a tool call from the start of its
// input, which is not yet whole JSON.
func (t *turnProgress) peekInput() map[string]any {
	input := map[string]any{}
	for _, match := range inputField.FindAllSubmatch(t.input, -1) {
		var value string
		if json.Unmarshal([]byte(`"`+string(match[2])+`"`), &value) == nil {
			input[string(match[1])] = value
		}
	}
	return input
}

func thousands(n int) string {
	digits := fmt.Sprint(n)
	var out strings.Builder
	for i, digit := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out.WriteByte(',')
		}
		out.WriteRune(digit)
	}
	return out.String()
}

// rateLimit says when Claude Code is near or over its rate limit. Within the
// limit, which it reports often, it says nothing.
func rateLimit(e event) []string {
	limit := "the rate limit"
	if e.RateLimit.Type != "" {
		limit = "the " + strings.ReplaceAll(e.RateLimit.Type, "_", "-") + " rate limit"
	}
	switch e.RateLimit.Status {
	case "allowed_warning":
		notice := "Near " + limit
		if e.RateLimit.Utilization > 0 {
			notice += fmt.Sprintf(" (%.0f%% used)", e.RateLimit.Utilization*100)
		}
		return []string{notice}
	case "rejected":
		notice := "Hit " + limit
		if e.RateLimit.ResetsAt > 0 {
			notice += ", resets at " + time.Unix(e.RateLimit.ResetsAt, 0).UTC().Format("2006-01-02 15:04 UTC")
		}
		return []string{notice}
	}
	return nil
}

// action names one tool call in a few words: the command it ran, the file it
// touched or what it searched for.
func action(b block, cwd string) string {
	text := func(key string) string {
		value, _ := b.Input[key].(string)
		return value
	}
	path := func() string {
		file := text("file_path")
		if file == "" {
			file = text("notebook_path")
		}
		return relative(cwd, file)
	}
	switch b.Name {
	case "Bash":
		return "Run " + firstLine(text("command"), 160)
	case "Read":
		return "Read " + path()
	case "Edit", "MultiEdit":
		return "Edit " + path()
	case "Write":
		return "Write " + path()
	case "NotebookEdit":
		return "Edit " + path()
	case "Grep":
		return "Search for " + firstLine(text("pattern"), 120)
	case "Glob":
		return "Find " + firstLine(text("pattern"), 120)
	case "WebFetch":
		return "Fetch " + text("url")
	case "WebSearch":
		return "Search the web for " + firstLine(text("query"), 120)
	case "Task", "Agent":
		return "Start a subagent: " + firstLine(text("description"), 120)
	case "TodoWrite":
		return "Update the plan"
	}
	return "Use " + b.Name
}

// resultText reads a tool result, which is a string or a list of text blocks.
func resultText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var blocks []block
	if json.Unmarshal(raw, &blocks) == nil {
		parts := make([]string, 0, len(blocks))
		for _, b := range blocks {
			parts = append(parts, b.Text)
		}
		return strings.Join(parts, "\n")
	}
	return ""
}
