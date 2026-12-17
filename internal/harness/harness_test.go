package harness

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/protocol"
)

func TestParseAgentReadsFrontMatterAndPrompt(t *testing.T) {
	agent, err := ParseAgent("review", "---\r\nharness: codex\r\nmodel: gpt-5\r\ncommand: /opt/bin/codex\r\n---\r\nReview the branch.\r\n")
	if err != nil {
		t.Fatal(err)
	}
	if !agent.Equal(Agent{Name: "review", Harness: "codex", Model: "gpt-5", Program: "/opt/bin/codex", Prompt: "Review the branch."}) {
		t.Fatalf("agent = %+v", agent)
	}
	args, stdin := agent.Command("Rules.", "Fix it.", "")
	if args[0] != "/opt/bin/codex" || !slices.Contains(args, "gpt-5") || stdin != "Rules.\n\n# The task\n\nFix it." {
		t.Fatalf("args = %q, stdin = %q", args, stdin)
	}
}

func TestParseAgentRejectsBadFiles(t *testing.T) {
	for _, test := range []struct{ name, body, want string }{
		{"no front matter", "Review.\n", "must start with ---"},
		{"unclosed", "---\nharness: claude\nReview.\n", "not closed"},
		{"no harness", "---\nmodel: x\n---\nReview.\n", "harness must be one of agy, claude, codex, pi"},
		{"unknown harness", "---\nharness: gemini\n---\nReview.\n", `not "gemini"`},
		{"unknown key", "---\nharness: claude\nsteps: 3\n---\nReview.\n", "steps"},
		{"empty prompt", "---\nharness: claude\n---\n\n", "prompt after the front matter is empty"},
		{"bad tool", "---\nharness: claude\ntools: [Read, \"Bash(git *)\"]\n---\nReview.\n", `tools: "Bash(git *)" is not a name`},
		{"tool twice", "---\nharness: claude\ntools: [Read, Read]\n---\nReview.\n", "tools: Read is listed twice"},
		{"bad server", "---\nharness: claude\nmcp: [../x]\n---\nReview.\n", `mcp: "../x" is not a name`},
		{"tools on codex", "---\nharness: codex\ntools: [Read]\n---\nReview.\n", "only the claude harness supports, not codex"},
		{"mcp on pi", "---\nharness: pi\nmcp: [linear]\n---\nReview.\n", "only the claude harness supports, not pi"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := ParseAgent("a", test.body); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestEachHarnessBuildsItsCommand(t *testing.T) {
	request := Request{System: "Rules.", Prompt: "Fix it.", Model: "m"}
	for _, test := range []struct {
		harness Harness
		args    []string
		stdin   string
	}{
		{Claude{}, []string{"claude", "--print", "--verbose", "--output-format", "stream-json", "--include-partial-messages", "--dangerously-skip-permissions", "--setting-sources", "project", "--strict-mcp-config", "--append-system-prompt", "Rules.", "--model", "m"}, "Fix it."},
		{Codex{}, []string{"codex", "exec", "--json", "--skip-git-repo-check", "--dangerously-bypass-approvals-and-sandbox", "--model", "m", "-"}, "Rules.\n\n# The task\n\nFix it."},
		{Pi{}, []string{"pi", "--print", "--mode", "json", "--no-session", "--append-system-prompt", "Rules.", "--model", "m", "--", "Fix it."}, ""},
		{Agy{}, []string{"agy", "--print", "Rules.\n\n# The task\n\nFix it.", "--output-format", "stream-json", "--dangerously-skip-permissions", "--model", "m"}, ""},
	} {
		args, stdin := test.harness.Command(request)
		if !slices.Equal(args, test.args) || stdin != test.stdin {
			t.Errorf("%s: args = %q, stdin = %q", test.harness.Name(), args, stdin)
		}
		if found, ok := Find(test.harness.Name()); !ok || found.Name() != test.harness.Name() {
			t.Errorf("Find(%q) = %v, %v", test.harness.Name(), found, ok)
		}
	}
	if args, _ := (Claude{}).Command(Request{System: "Rules."}); slices.Contains(args, "--model") || slices.Contains(args, "--tools") || slices.Contains(args, "--mcp-config") {
		t.Fatalf("an empty model, tools or MCP config still passed a flag: %q", args)
	}
	args, _ := (Claude{}).Command(Request{System: "Rules.", Tools: []string{"Read", "Grep"}, MCPConfig: "/control/mcp-1.json"})
	if tools := slices.Index(args, "--tools"); tools < 0 || args[tools+1] != "Read,Grep" {
		t.Fatalf("tools: %q", args)
	}
	if config := slices.Index(args, "--mcp-config"); config < 0 || args[config+1] != "/control/mcp-1.json" {
		t.Fatalf("mcp config: %q", args)
	}
	if args, stdin := (Pi{}).Command(Request{System: "Rules.", Prompt: "--help\n- list item"}); stdin != "" || len(args) < 2 || args[len(args)-2] != "--" || args[len(args)-1] != "--help\n- list item" {
		t.Fatalf("pi flag-like prompt: args = %q, stdin = %q", args, stdin)
	}
}

const codexStream = `{"type":"thread.started","thread_id":"t1"}
{"type":"turn.started"}
{"type":"item.completed","item":{"id":"i0","type":"agent_message","text":"Looking at the retry.\n"}}
{"type":"item.started","item":{"id":"i1","type":"command_execution","command":"go test ./...","status":"in_progress"}}
{"type":"item.completed","item":{"id":"i1","type":"command_execution","command":"go test ./...","exit_code":1,"status":"failed"}}
{"type":"item.completed","item":{"id":"i2","type":"file_change","changes":[{"path":"/work/upload.go","kind":"update"}],"status":"completed"}}
{"type":"item.completed","item":{"id":"i3","type":"mcp_tool_call","server":"linear","tool":"get_issue","status":"completed"}}
not json at all
{"type":"turn.completed","usage":{"input_tokens":120,"cached_input_tokens":100,"output_tokens":30}}
`

func TestCodexFormatTurnsEventsIntoLines(t *testing.T) {
	var out bytes.Buffer
	usage, err := Codex{}.Format(strings.NewReader(codexStream), &out, "/work")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"Codex started",
		"Looking at the retry.",
		ActionPrefix + "Run go test ./...",
		"  failed with status 1",
		ActionPrefix + "Edit upload.go",
		ActionPrefix + "Use linear get_issue",
		"not json at all",
		"Finished turn 1",
	}, "\n") + "\n"
	if out.String() != want {
		t.Fatalf("output =\n%s\nwant\n%s", out.String(), want)
	}
	if usage == nil || usage.Tokens != 150 || usage.Cost != 0 {
		t.Fatalf("usage = %+v", usage)
	}
}

const piStream = `{"type":"agent_start"}
{"type":"turn_start"}
{"type":"tool_execution_start","toolCallId":"c1","toolName":"read","args":{"path":"/work/upload.go"}}
{"type":"tool_execution_end","toolCallId":"c1","toolName":"read","isError":false}
{"type":"tool_execution_start","toolCallId":"c2","toolName":"bash","args":{"command":"go test ./...\necho done"}}
{"type":"tool_execution_end","toolCallId":"c2","toolName":"bash","isError":true}
{"type":"message_end","message":{"role":"user","content":[{"type":"text","text":"ignored"}]}}
{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Fixed the retry."}],"usage":{"input":100,"output":20,"cacheRead":5,"cacheWrite":5,"cost":{"total":0.25}},"stopReason":"stop"}}
{"type":"turn_end"}
{"type":"agent_end"}
`

func TestPiFormatTurnsEventsIntoLines(t *testing.T) {
	var out bytes.Buffer
	usage, err := Pi{}.Format(strings.NewReader(piStream), &out, "/work")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"Pi started",
		ActionPrefix + "Read upload.go",
		ActionPrefix + "Run go test ./...",
		"  failed: bash",
		"Fixed the retry.",
		"Finished after 1 turns",
	}, "\n") + "\n"
	if out.String() != want {
		t.Fatalf("output =\n%s\nwant\n%s", out.String(), want)
	}
	if usage == nil || usage.Tokens != 130 || usage.Cost != 0.25 {
		t.Fatalf("usage = %+v", usage)
	}
}

// agyStream is a real agy 1.5.14 run with gemini-4-neon-high, with the init
// tool list cut short, a failing command and an edit added.
const agyStream = `{"event":"init","conversation_id":"c1","init":{"model":"gemini-4-neon-high","cwd":"/work","tools":["run_command","view_file"],"permission_mode":"always-proceed"}}
{"event":"step_update","step_update":{"conversation_id":"c1","step_index":0,"state":"DONE","step_type":"user_input"}}
{"event":"step_update","step_update":{"conversation_id":"c1","step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"Looking at the retry.","usage":{"input_tokens":8636,"output_tokens":73,"total_tokens":8709}}}
{"event":"step_update","step_update":{"conversation_id":"c1","step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"go test ./...\necho done"}}}}
{"event":"step_update","step_update":{"conversation_id":"c1","step_index":2,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"go test ./..."},"output":"Created At: 2026-11-21T22:47:16Z\nCommand exited with code 1.\n\nCommand output:\nFAIL\r\n"}}}
{"event":"step_update","step_update":{"conversation_id":"c1","step_index":3,"state":"ACTIVE","step_type":"tool","tool_name":"replace_file_content","tool_info":{"name":"replace_file_content","parameters":{"TargetFile":"/work/upload.go"}}}}
{"event":"step_update","step_update":{"conversation_id":"c1","step_index":3,"state":"DONE","step_type":"tool","tool_name":"replace_file_content","tool_info":{"name":"replace_file_content","output":"ok"}}}
not json at all
{"event":"step_update","step_update":{"conversation_id":"c1","step_index":4,"state":"ACTIVE","step_type":"agent_response","text_delta":"done"}}
{"event":"step_update","step_update":{"conversation_id":"c1","step_index":4,"state":"DONE","step_type":"agent_response","text_delta":"\n","usage":{"input_tokens":2214,"output_tokens":10,"cache_read_tokens":6579,"total_tokens":2224}}}
{"event":"result","result":{"conversation_id":"c1","status":"SUCCESS","response":"done\n","num_turns":1,"usage":{"input_tokens":10850,"output_tokens":83,"thinking_tokens":42,"cache_read_tokens":6579,"total_tokens":10933}}}
`

func TestAgyFormatTurnsEventsIntoLines(t *testing.T) {
	var out bytes.Buffer
	usage, err := Agy{}.Format(strings.NewReader(agyStream), &out, "/work")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"Antigravity started with gemini-4-neon-high",
		"Looking at the retry.",
		ActionPrefix + "Run go test ./...",
		"  failed with status 1",
		ActionPrefix + "Edit upload.go",
		"not json at all",
		"done",
		"Finished after 1 turns",
	}, "\n") + "\n"
	if out.String() != want {
		t.Fatalf("output =\n%s\nwant\n%s", out.String(), want)
	}
	if usage == nil || usage.Tokens != 10933+6579 || usage.Cost != 0 || !usage.CostUnknown || usage.Model != "gemini-4-neon-high" {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestAgyFormatReportsAFailedRun(t *testing.T) {
	var out bytes.Buffer
	stream := `{"event":"step_update","step_update":{"state":"ACTIVE","step_type":"agent_response","text_delta":"Half an"}}
a warning line
{"event":"step_update","step_update":{"state":"ACTIVE","step_type":"agent_response","text_delta":" answer"}}
{"event":"result","result":{"status":"ERROR","error":{"message":"authentication required"},"usage":{"total_tokens":10}}}
`
	usage, err := Agy{}.Format(strings.NewReader(stream), &out, "/work")
	if err != nil {
		t.Fatal(err)
	}
	// Text cut off by a failure is kept, and an unknown line between its
	// pieces does not lose it.
	if want := "a warning line\nStopped: authentication required\nHalf an answer\n"; out.String() != want {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}
	if usage == nil || usage.Tokens != 10 {
		t.Fatalf("usage = %+v", usage)
	}
}

// A step that runs two agents lists both, in order, and adds their usage.
func TestRecordAgentListsEveryAgentInAStep(t *testing.T) {
	path := filepath.Join(t.TempDir(), UsageFile)
	RecordAgent(path, protocol.Agent{Name: "revise", Harness: "claude"})
	addUsage(path, NoSlot, Usage{Tokens: 10, Cost: 0.5})
	RecordAgent(path, protocol.Agent{Name: "review", Harness: "agy", Model: "gemini-4-neon-high"})
	addUsage(path, NoSlot, Usage{Tokens: 5})
	usage := readUsage(path)
	want := []protocol.Agent{{Name: "revise", Harness: "claude"}, {Name: "review", Harness: "agy", Model: "gemini-4-neon-high"}}
	if !slices.Equal(usage.Agents, want) || usage.Tokens != 15 || usage.Cost != 0.5 {
		t.Fatalf("usage = %+v", usage)
	}
}

// Agents a step runs side by side record into one usage file at once. None
// loses another's agent or usage, and each model goes to the agent that ran
// on it, whichever finishes first.
func TestAgentsRunSideBySideKeepEachOthersUsage(t *testing.T) {
	path := filepath.Join(t.TempDir(), UsageFile)
	const agents = 12
	slots := make(chan int, agents)
	var started sync.WaitGroup
	for i := range agents {
		started.Add(1)
		go func() {
			defer started.Done()
			slots <- RecordAgent(path, protocol.Agent{Name: fmt.Sprintf("agent-%d", i), Harness: "claude"})
		}()
	}
	started.Wait()
	close(slots)
	var finished sync.WaitGroup
	for slot := range slots {
		finished.Add(1)
		go func() {
			defer finished.Done()
			addUsage(path, slot, Usage{Tokens: 10, Cost: 0.25, Model: fmt.Sprintf("model-%d", slot)})
		}()
	}
	finished.Wait()

	usage := readUsage(path)
	if len(usage.Agents) != agents || usage.Tokens != 10*agents || usage.Cost != 0.25*agents {
		t.Fatalf("usage = %+v", usage)
	}
	for slot, agent := range usage.Agents {
		if agent.Model != fmt.Sprintf("model-%d", slot) {
			t.Fatalf("agent %d = %+v, want model-%d", slot, agent, slot)
		}
	}
	if _, err := os.Stat(path + ".lock"); !os.IsNotExist(err) {
		t.Fatalf("lock left behind: %v", err)
	}
}

// A lock left by an agent that died holding it does not stop the next one
// from recording.
func TestAStaleUsageLockIsTakenOver(t *testing.T) {
	path := filepath.Join(t.TempDir(), UsageFile)
	if err := os.WriteFile(path+".lock", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * usageLockStale)
	if err := os.Chtimes(path+".lock", old, old); err != nil {
		t.Fatal(err)
	}
	if slot := RecordAgent(path, protocol.Agent{Name: "review", Harness: "claude"}); slot != 0 {
		t.Fatalf("slot = %d", slot)
	}
	if usage := readUsage(path); len(usage.Agents) != 1 {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestInstalledListsTheHarnessesOnPath(t *testing.T) {
	lookPath := func(name string) (string, error) {
		if name == "claude" || name == "agy" {
			return "/usr/local/bin/" + name, nil
		}
		return "", errors.New("not found")
	}
	if got := Installed(lookPath); strings.Join(got, ",") != "agy,claude" {
		t.Fatalf("installed = %v", got)
	}
}

// An agent that left its model to the harness shows the model the harness
// started with, and a harness with no cost marks the step's cost unknown.
func TestAStepShowsTheModelItsHarnessChoseAndAnUnknownCost(t *testing.T) {
	path := filepath.Join(t.TempDir(), UsageFile)
	RecordAgent(path, protocol.Agent{Name: "implement", Harness: "claude"})
	addUsage(path, NoSlot, Usage{Tokens: 10, Cost: 0.5, Model: "claude-opus-5-5"})
	RecordAgent(path, protocol.Agent{Name: "review", Harness: "agy", Model: "gemini-4-neon-high"})
	addUsage(path, NoSlot, Usage{Tokens: 5, CostUnknown: true, Model: "gemini-4-neon"})
	usage := readUsage(path)
	want := []protocol.Agent{{Name: "implement", Harness: "claude", Model: "claude-opus-5-5"}, {Name: "review", Harness: "agy", Model: "gemini-4-neon-high"}}
	if !slices.Equal(usage.Agents, want) || usage.Tokens != 15 || usage.Cost != 0.5 || !usage.CostUnknown {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestAgentOverrideAndMergeOverride(t *testing.T) {
	base := Agent{Name: "review", Harness: "codex", Model: "gpt-5", Program: "/opt/codex", Prompt: "Review."}

	same, err := base.Override("", "")
	if err != nil || !same.Equal(base) {
		t.Fatalf("no override: %+v, err = %v", same, err)
	}

	modelOnly, err := base.Override("", "gpt-5-mini")
	if err != nil || modelOnly.Harness != "codex" || modelOnly.Model != "gpt-5-mini" || modelOnly.Program != "/opt/codex" {
		t.Fatalf("model only: %+v, err = %v", modelOnly, err)
	}

	sameHarness, err := base.Override("codex", "")
	if err != nil || !sameHarness.Equal(base) {
		t.Fatalf("same harness: %+v, err = %v", sameHarness, err)
	}

	switchedNoModel, err := base.Override("agy", "")
	if err != nil || switchedNoModel.Harness != "agy" || switchedNoModel.Model != "" || switchedNoModel.Program != "" {
		t.Fatalf("switched harness without model should clear model and program: %+v, err = %v", switchedNoModel, err)
	}

	switchedWithModel, err := base.Override("agy", "gemini-4-neon-high")
	if err != nil || switchedWithModel.Harness != "agy" || switchedWithModel.Model != "gemini-4-neon-high" || switchedWithModel.Program != "" {
		t.Fatalf("switched harness with model: %+v, err = %v", switchedWithModel, err)
	}

	if _, err := base.Override("bogus", ""); err == nil || !strings.Contains(err.Error(), `not "bogus"`) {
		t.Fatalf("invalid harness error = %v", err)
	}

	for _, test := range []struct {
		baseH, baseM, overH, overM string
		wantH, wantM               string
	}{
		{"", "", "agy", "gemini-4-neon-high", "agy", "gemini-4-neon-high"},
		{"agy", "gemini-4-neon-high", "", "", "agy", "gemini-4-neon-high"},
		{"agy", "gemini-4-neon-high", "", "gemini-4-flash", "agy", "gemini-4-flash"},
		{"agy", "gemini-4-neon-high", "agy", "", "agy", "gemini-4-neon-high"},
		{"agy", "gemini-4-neon-high", "claude", "", "claude", ""},
		{"agy", "gemini-4-neon-high", "claude", "opus", "claude", "opus"},
		{"", "opus", "agy", "", "agy", ""},
	} {
		h, m := MergeOverride(test.baseH, test.baseM, test.overH, test.overM)
		if h != test.wantH || m != test.wantM {
			t.Errorf("MergeOverride(%q, %q, %q, %q) = (%q, %q), want (%q, %q)", test.baseH, test.baseM, test.overH, test.overM, h, m, test.wantH, test.wantM)
		}
	}
}

func TestParseAgentReadsToolsAndMCPServers(t *testing.T) {
	agent, err := ParseAgent("triage", "---\nharness: claude\ntools: [Read, Grep]\nmcp: [linear]\n---\nTriage it.\n")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(agent.Tools, []string{"Read", "Grep"}) || !slices.Equal(agent.MCP, []string{"linear"}) || !agent.Limited() {
		t.Fatalf("agent = %+v", agent)
	}
	args, _ := agent.Command("Rules.", "Fix it.", "/control/mcp.json")
	if !slices.Contains(args, "Read,Grep") || !slices.Contains(args, "/control/mcp.json") {
		t.Fatalf("args = %q", args)
	}
	// An empty list is the same as no list: the harness's own tools.
	open, err := ParseAgent("open", "---\nharness: codex\ntools: []\nmcp: []\n---\nDo it.\n")
	if err != nil || open.Tools != nil || open.MCP != nil || open.Limited() {
		t.Fatalf("empty lists: %+v, err = %v", open, err)
	}
	// Switching a limited agent to a harness that cannot limit it is refused
	// when it runs, not silently given every tool.
	switched, err := agent.Override("codex", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := switched.CheckAccess(); err == nil || !strings.Contains(err.Error(), "agent triage sets tools or mcp") {
		t.Fatalf("CheckAccess = %v", err)
	}
}

func TestAnAgentMayUseOnlySomeToolsOfAServer(t *testing.T) {
	agent, err := ParseAgent("triage", "---\nharness: claude\nmcp:\n  linear: [get_issue, list_issues]\n  sentry: all\n---\nTriage.\n")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(agent.MCP, []string{"linear", "sentry"}) || !slices.Equal(agent.MCPTools["linear"], []string{"get_issue", "list_issues"}) || len(agent.MCPTools) != 1 {
		t.Fatalf("agent = %+v", agent)
	}
	// Its built-in tools are the standard set, linear's two tools, and all of
	// sentry's.
	allowed := agent.AllowedTools()
	for _, want := range []string{"Bash", "Edit", "Read", "mcp__linear__get_issue", "mcp__linear__list_issues", "mcp__sentry"} {
		if !slices.Contains(allowed, want) {
			t.Errorf("allowed %q lacks %s", allowed, want)
		}
	}
	if slices.Contains(allowed, "mcp__linear") {
		t.Fatalf("allowed every linear tool: %q", allowed)
	}
	args, _ := agent.Command("Rules.", "Fix it.", "/control/mcp.json")
	if slices.Contains(args, "--dangerously-skip-permissions") || !slices.Contains(args, "dontAsk") {
		t.Fatalf("a limited server still bypasses permission checks: %q", args)
	}
	if rules := slices.Index(args, "--allowedTools"); rules < 0 || !strings.Contains(args[rules+1], "mcp__linear__get_issue") {
		t.Fatalf("args = %q", args)
	}

	// With a tools list, only those built-in tools are allowed.
	agent.Tools = []string{"Read"}
	if allowed := agent.AllowedTools(); slices.Contains(allowed, "Bash") || !slices.Contains(allowed, "Read") {
		t.Fatalf("allowed = %q", allowed)
	}
	// With no limited server, nothing changes from before.
	open, err := ParseAgent("open", "---\nharness: claude\nmcp: [linear]\n---\nDo it.\n")
	if err != nil || open.AllowedTools() != nil || open.MCPTools != nil {
		t.Fatalf("open = %+v, err = %v", open, err)
	}
	if args, _ := open.Command("Rules.", "Fix it.", ""); !slices.Contains(args, "--dangerously-skip-permissions") {
		t.Fatalf("args = %q", args)
	}

	for _, test := range []struct{ body, want string }{
		{"mcp:\n  linear: []\n", "list the tools it may use, or write all"},
		{"mcp:\n  linear: some\n", "write all, or a list of its tools"},
		{"mcp:\n  linear: [\"get issue\"]\n", `mcp: linear: "get issue" is not a name`},
		{"mcp:\n  linear: [a, a]\n", "a is listed twice"},
		{"mcp: linear\n", "list the servers, or map each one"},
	} {
		if _, err := ParseAgent("a", "---\nharness: claude\n"+test.body+"---\nDo it.\n"); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%q: error = %v, want %q", test.body, err, test.want)
		}
	}
}
