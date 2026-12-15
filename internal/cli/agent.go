package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/owainlewis/machinist/internal/harness"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
	"github.com/spf13/cobra"
)

// newAgentCommand runs one of the factory's agents inside a step. A preset
// step with agent: <name> runs it.
func newAgentCommand(options *commandOptions) *cobra.Command {
	var taskFile string
	command := &cobra.Command{
		Use:   "agent <name>",
		Short: "Run one of the factory's agents inside a step",
		Long: "Run the agent in $MACHINIST_DIR/agents/<name>.md on the job's prompt. Its system prompt is where it is working, " +
			"then its rules, then the agent file's prompt. Its rules are the shared prompts the pipeline's rules name " +
			"(MACHINIST_RULES), in order; a pipeline that names none gives it no rules. MACHINIST_HARNESS and MACHINIST_MODEL, when set, " +
			"override the harness and model from the agent file. Progress prints as readable lines, " +
			"and the tokens and cost the agent reports are recorded. It exits with the agent's exit code.\n\n" +
			"With --task-file, the agent works on that file instead of the job's prompt, so a step can hand one agent " +
			"only part of the job. Agents run side by side in one step each record their own usage.\n\n" +
			"An agent whose file lists tools gets only those built-in tools, and one that lists mcp gets those servers from " +
			"$MACHINIST_DIR/mcp/, with each ${NAME} in them filled in from this runner's environment, and no other MCP server.",
		Args: cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			control := os.Getenv("MACHINIST_DIR")
			if control == "" {
				return errors.New("machinist agent runs inside a step, where MACHINIST_DIR is set")
			}
			task := filepath.Join(control, "prompt.md")
			if taskFile != "" {
				task = taskFile
			}
			system, prompt, agent, err := agentTurn(control, args[0], task)
			if err != nil {
				return err
			}
			mcpConfig, err := writeMCPConfig(control, agent)
			if err != nil {
				return fmt.Errorf("agent %s: %w", agent.Name, err)
			}
			if mcpConfig != "" {
				defer os.Remove(mcpConfig)
			}
			argv, stdin := agent.Command(system, prompt, mcpConfig)
			usagePath := harness.UsagePath(control)
			slot := harness.RecordAgent(usagePath, protocol.Agent{Name: agent.Name, Harness: agent.Harness, Model: agent.Model})
			code, err := harness.Run(command.Context(), agent.Format(), argv, strings.NewReader(stdin), options.stdout, options.stderr, usagePath, slot)
			if err != nil {
				return fmt.Errorf("agent %s: %w", agent.Name, err)
			}
			if code != 0 {
				return &runner.OutcomeError{State: runner.State(fmt.Sprintf("agent %s exited with status %d", agent.Name, code)), ExitCode: code}
			}
			return nil
		},
	}
	command.Flags().StringVar(&taskFile, "task-file", "", "work on this file instead of the job's prompt ($MACHINIST_DIR/prompt.md)")
	return command
}

// agentTurn reads the agent file and builds its system prompt, and reads its
// task from taskPath: the job's prompt, or the file --task-file names.
func agentTurn(control, name, taskPath string) (system, task string, agent harness.Agent, err error) {
	body, err := os.ReadFile(filepath.Join(control, "agents", name+".md"))
	if err != nil {
		return "", "", harness.Agent{}, fmt.Errorf("agent %s is not in the factory's agents/: %w", name, err)
	}
	agent, err = harness.ParseAgent(name, string(body))
	if err != nil {
		return "", "", harness.Agent{}, fmt.Errorf("agents/%s.md: %w", name, err)
	}
	agent, err = agent.Override(strings.TrimSpace(os.Getenv("MACHINIST_HARNESS")), strings.TrimSpace(os.Getenv("MACHINIST_MODEL")))
	if err != nil {
		return "", "", harness.Agent{}, fmt.Errorf("MACHINIST_HARNESS: %w", err)
	}
	// A job or step may switch the agent to a harness that cannot limit it.
	if err := agent.CheckAccess(); err != nil {
		return "", "", harness.Agent{}, err
	}
	header := fmt.Sprintf("You are working in a clone of %s on branch %s.",
		os.Getenv("MACHINIST_REPO"), os.Getenv("MACHINIST_BRANCH"))
	if baseBranch := os.Getenv("MACHINIST_BASE_BRANCH"); baseBranch != "" {
		baseRef := os.Getenv("MACHINIST_BASE_REF")
		if baseRef == "" {
			baseRef = protocol.BaseRef(baseBranch)
		}
		header += fmt.Sprintf("\nThe target base branch is %s (base ref: %s).", baseBranch, baseRef)
	}
	header += fmt.Sprintf("\nThe control directory is %s. Files named below without a path are there.", control)
	parts := []string{header}
	rules, err := agentRules(control)
	if err != nil {
		return "", "", harness.Agent{}, err
	}
	parts = append(parts, rules...)
	parts = append(parts, agent.Prompt)
	// The step's prompt says what the agent is for in this step.
	if step := strings.TrimSpace(os.Getenv("MACHINIST_STEP_PROMPT")); step != "" {
		parts = append(parts, "## This step\n\n"+step)
	}
	prompt, err := os.ReadFile(taskPath)
	if taskPath == filepath.Join(control, "prompt.md") {
		if err != nil {
			return "", "", harness.Agent{}, fmt.Errorf("read the job's prompt: %w", err)
		}
	} else if err != nil {
		return "", "", harness.Agent{}, fmt.Errorf("read the task file: %w", err)
	} else if strings.TrimSpace(string(prompt)) == "" {
		// A brief another step forgot to write must not run an agent on nothing.
		return "", "", harness.Agent{}, fmt.Errorf("the task file %s is empty", taskPath)
	}
	return strings.Join(parts, "\n\n"), string(prompt), agent, nil
}

// agentRules are the rules an agent follows, in order: the shared prompts its
// pipeline names in MACHINIST_RULES, comma-separated. A pipeline that names
// none gives its agents no rules. A named rule that is missing fails the step
// rather than run the agent without it.
func agentRules(control string) ([]string, error) {
	var rules []string
	for _, name := range strings.Split(os.Getenv("MACHINIST_RULES"), ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if !protocol.ValidControlFileName(name + ".md") {
			return nil, fmt.Errorf("MACHINIST_RULES: invalid prompt name %q", name)
		}
		body, err := os.ReadFile(filepath.Join(control, "prompts", name+".md"))
		if err != nil {
			return nil, fmt.Errorf("the pipeline's rules name prompts/%s.md, which this run does not have: %w", name, err)
		}
		if text := strings.TrimSpace(string(body)); text != "" {
			rules = append(rules, text)
		}
	}
	return rules, nil
}

// mcpTokens are the run's OAuth access tokens for MCP servers, by server. It
// takes them out of the environment, so the agent and the commands it runs
// get each token only in the MCP config of a server it may use.
func mcpTokens() (map[string]string, error) {
	body := os.Getenv(protocol.MCPTokensEnv)
	os.Unsetenv(protocol.MCPTokensEnv)
	if body == "" {
		return nil, nil
	}
	var tokens map[string]string
	if err := json.Unmarshal([]byte(body), &tokens); err != nil {
		return nil, fmt.Errorf("%s: %w", protocol.MCPTokensEnv, err)
	}
	return tokens, nil
}

// writeMCPConfig writes the agent's MCP servers, with the runner's secrets
// filled in, to a file in the control directory only this user can read, and
// returns its path. An agent with no MCP servers has no file.
func writeMCPConfig(control string, agent harness.Agent) (string, error) {
	tokens, err := mcpTokens()
	if err != nil {
		return "", err
	}
	if len(agent.MCP) == 0 {
		return "", nil
	}
	servers := make(map[string]harness.MCPServer, len(agent.MCP))
	for _, name := range agent.MCP {
		path := harness.MCPPath(name)
		body, err := os.ReadFile(filepath.Join(control, filepath.FromSlash(path)))
		if err != nil {
			return "", fmt.Errorf("MCP server %s is not in the factory's mcp/: %w", name, err)
		}
		server, err := harness.ParseMCPServer(string(body))
		if err != nil {
			return "", fmt.Errorf("%s: %w", path, err)
		}
		if servers[name], err = server.Expand(os.LookupEnv); err != nil {
			return "", fmt.Errorf("MCP server %s: %w", name, err)
		}
		if server.UsesOAuth() {
			token := tokens[name]
			if token == "" {
				return "", fmt.Errorf("MCP server %s signs in with OAuth, and this run has no token for it: connect it in Settings → Pipelines and agents → MCP servers, or on My Account", name)
			}
			servers[name] = servers[name].SignedIn(token)
		}
	}
	config, err := harness.MCPConfig(servers)
	if err != nil {
		return "", err
	}
	file, err := os.CreateTemp(control, "mcp-*.json")
	if err != nil {
		return "", err
	}
	if _, err := file.Write(config); err != nil {
		file.Close()
		os.Remove(file.Name())
		return "", err
	}
	if err := file.Close(); err != nil {
		os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}
