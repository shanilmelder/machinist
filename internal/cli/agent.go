package cli

import (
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
			"then prompts/rules.md if there is one, then the agent file's prompt. MACHINIST_HARNESS and MACHINIST_MODEL, when set, " +
			"override the harness and model from the agent file. Progress prints as readable lines, " +
			"and the tokens and cost the agent reports are recorded. It exits with the agent's exit code.\n\n" +
			"With --task-file, the agent works on that file instead of the job's prompt, so a step can hand one agent " +
			"only part of the job. Agents run side by side in one step each record their own usage.",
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
			argv, stdin := agent.Command(system, prompt)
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
	if rules, err := os.ReadFile(filepath.Join(control, "prompts", "rules.md")); err == nil && strings.TrimSpace(string(rules)) != "" {
		parts = append(parts, strings.TrimSpace(string(rules)))
	}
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
