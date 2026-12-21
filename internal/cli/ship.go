package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/owainlewis/machinist/internal/forge"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/ship"
	"github.com/spf13/cobra"
)

// newMergeCommand hands the job's pull request to the control plane, which
// merges it when the rules allow. The rules are code, so no agent decides
// whether a change merges.
func newMergeCommand(options *commandOptions) *cobra.Command {
	var withoutReview bool
	var requireGate bool
	command := &cobra.Command{
		Use:   "merge",
		Short: "Have the control plane merge the job's pull request once its checks pass, inside a step",
		Long: "Hand the open pull request on $MACHINIST_BRANCH to the control plane, with the verdict in review.json and optional merge-gate.json, and end " +
			"at once, so the runner does not wait on CI. The control plane merges it when github.auto_merge is on, the " +
			"review accepted the change, the merge gate approved it (when present), and every check passed. result.md says " +
			"whether it will merge or stays open, and why.",
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			control, err := controlDirectory("merge")
			if err != nil {
				return err
			}
			pullRequests, err := runPullRequests()
			if err != nil {
				return err
			}
			return ship.Merge(command.Context(), ship.MergeOptions{
				Control:       control,
				Branch:        os.Getenv("MACHINIST_BRANCH"),
				AutoMerge:     os.Getenv("MACHINIST_AUTO_MERGE") == "true",
				WithoutReview: withoutReview,
				RequireGate:   requireGate,
				PullRequests:  pullRequests,
				GH:            runGH,
				Log:           options.stdout,
			})
		},
	}
	command.Flags().BoolVar(&withoutReview, "without-review", false, "merge when there is no review.json, for presets with no review step")
	command.Flags().BoolVar(&requireGate, "require-gate", false, "require a valid merge-gate.json before auto-merging")
	return command
}

// newFileIssuesCommand files an approved plan's tasks as GitHub issues, or as
// Azure Boards work items in an Azure DevOps job.
func newFileIssuesCommand(options *commandOptions) *cobra.Command {
	var label, template, workItemType string
	var batch bool
	command := &cobra.Command{
		Use:   "file-issues",
		Short: "File the tasks of the approved plan.md as GitHub issues or Azure Boards work items, inside a step",
		Long: "Read plan.md in the control directory, whose tasks are \"## 1. <title>\" headings each followed by a " +
			"\"Blocked by: none\" or \"Blocked by: 1, 2\" line, and optionally a \"Waits on: #16674\" line naming issues from " +
			"before the plan, and file each task as an issue in $MACHINIST_REPO, in order. " +
			"A task whose title an open issue already has keeps that issue. Each issue says which issues block it, linked " +
			"as GitHub's blocked-by relation where the repository allows. The issues go to $MACHINIST_OUTPUT as the " +
			"filed_issues output: once a person has approved the job at a gate, Machinist starts each issue when the " +
			"issues it is blocked by have closed. result.md is a checklist of them all, which Machinist posts on the " +
			"issue the job came from. With --template, each issue is filed from that issue template in the checked-out " +
			"repository: its title prefix, labels and assignees, less --label, which would start blocked issues early. " +
			"In an Azure DevOps job, each task is filed instead as an Azure Boards work item in the repository's project, " +
			"of --type or else the process's type for product work (User Story, Product Backlog Item, Requirement or " +
			"Issue). It links the work items it waits on as predecessors, and the work item the job came from as its " +
			"parent; a template's labels become tags, and its assignees are left off. With --batch, only the batch " +
			"machinist plan-batch chose is filed, after the tasks earlier batches filed, which filed-issues.json lists; " +
			"the step's remaining output is how many tasks are left, for the loop's until. While teams are on, each issue " +
			"or work item also gets the label of the team its task is for: the one its \"Team: <label>\" line names, of " +
			"$MACHINIST_TEAM_LABELS, or else the job's team's, $MACHINIST_TEAM_LABEL. The filed_issue_teams output says " +
			"which, so Machinist starts each for its team.",
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			control, err := controlDirectory("file-issues")
			if err != nil {
				return err
			}
			fileOptions := ship.FileIssuesOptions{
				Control:    control,
				Repo:       os.Getenv("MACHINIST_REPO"),
				JobID:      os.Getenv("MACHINIST_JOB_ID"),
				Output:     os.Getenv("MACHINIST_OUTPUT"),
				Label:      label,
				TeamLabel:  os.Getenv("MACHINIST_TEAM_LABEL"),
				TeamLabels: ship.PlanTeamsFromEnv().Labels,
				Batch:      batch,
				GH:         runGH,
				Log:        options.stdout,
			}
			if template != "" {
				loaded, err := ship.LoadIssueTemplate(".", control, template)
				if err != nil {
					return err
				}
				fileOptions.Template = &loaded
			}
			if runHost() == forge.AzureDevOps {
				client, repo, err := azureRun()
				if err != nil {
					return err
				}
				return ship.FileWorkItems(command.Context(), ship.FileWorkItemsOptions{
					Control:    control,
					Repo:       repo,
					Client:     client,
					JobID:      fileOptions.JobID,
					Output:     fileOptions.Output,
					Template:   fileOptions.Template,
					Label:      label,
					TeamLabel:  fileOptions.TeamLabel,
					TeamLabels: fileOptions.TeamLabels,
					Type:       workItemType,
					Batch:      batch,
					Log:        options.stdout,
				})
			}
			return ship.FileIssues(command.Context(), fileOptions)
		},
	}
	command.Flags().StringVar(&template, "template", "", "an issue template to file each issue from: by name (feature), the repository's in .github/ISSUE_TEMPLATE or else the shared prompt prompts/<name>.md; prompts/<name>; or a path in the repository")
	command.Flags().StringVar(&label, "label", "machinist", "the label that has Machinist start a job on an issue (github_issues.label, or azure_devops.boards.tag), kept off issues a --template would label with it")
	command.Flags().BoolVar(&batch, "batch", false, "file only the batch machinist plan-batch chose, for a plan filed in batches")
	command.Flags().StringVar(&workItemType, "type", "", "Azure DevOps jobs only: the work item type to file, such as \"User Story\"; empty picks the project process's type for product work")
	// Machinist starts the issues itself now. Pipelines made from the first
	// plan-to-issues recipe still pass --start, so it is kept, and ignored.
	command.Flags().Bool("start", false, "")
	_ = command.Flags().MarkHidden("start")
	return command
}

// newPlanSummaryCommand checks a planner's plan and writes what its gate
// shows.
func newPlanSummaryCommand(options *commandOptions) *cobra.Command {
	var batch bool
	command := &cobra.Command{
		Use:   "plan-summary",
		Short: "Check plan.md and write plan-summary.md for the plan's gate, inside a step",
		Long: "Read plan.md in the control directory and check that machinist file-issues can file it, then write " +
			"plan-summary.md, for a gate's details: the plan itself, or, when it is larger than a gate shows (64 KiB), " +
			"its introduction and each task's title and blockers. Keep plan.md in the pipeline (keep: [plan.md]) so " +
			"file-issues still has the whole plan after the gate. With --batch, the summary is the batch machinist " +
			"plan-batch chose: the plan's introduction, the batch's tasks in full, and the later tasks by title. " +
			"While teams are on, a task's \"Team: <label>\" line, under its \"Blocked by:\" line, must name a team of " +
			"$MACHINIST_TEAM_LABELS; a task without one is the job's team's. The plan_teams output lists the teams " +
			"of the tasks shown, and a person of each, or an admin, approves the gate.",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			control, err := controlDirectory("plan-summary")
			if err != nil {
				return err
			}
			return ship.SummarizePlan(control, batch, ship.PlanTeamsFromEnv(), os.Getenv("MACHINIST_OUTPUT"), options.stdout)
		},
	}
	command.Flags().BoolVar(&batch, "batch", false, "summarize only the batch machinist plan-batch chose")
	return command
}

// newPlanBatchCommand chooses the next batch of a plan filed in batches.
func newPlanBatchCommand(options *commandOptions) *cobra.Command {
	var size, rounds int
	command := &cobra.Command{
		Use:   "plan-batch",
		Short: "Choose the next batch of tasks of a plan filed in batches, inside a loop's step",
		Long: "For a plan approved and filed a batch at a time, round a pipeline loop: choose the tasks after those " +
			"earlier batches filed, at most --size of them, and write batch.json, which plan-summary --batch and " +
			"file-issues --batch read, and batch.md, the planner's brief. Before there is a plan.md, the brief asks for " +
			"an outline of the whole goal with its first --size tasks written in full; after, for the next tasks in full. " +
			"A batch grows past --size when the tasks left would not fit in the loop's --rounds otherwise, counting from " +
			"$MACHINIST_ITERATION. Keep plan.md, batch.json and filed-issues.json in the pipeline (keep:), so they last " +
			"across each batch's gate.",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			control, err := controlDirectory("plan-batch")
			if err != nil {
				return err
			}
			iteration, _ := strconv.Atoi(os.Getenv("MACHINIST_ITERATION"))
			return ship.PlanBatch(ship.PlanBatchOptions{
				Control:   control,
				Size:      size,
				Rounds:    rounds,
				Iteration: iteration,
				Log:       options.stdout,
			})
		},
	}
	command.Flags().IntVar(&size, "size", 20, "how many tasks a batch writes in full and files")
	command.Flags().IntVar(&rounds, "rounds", 10, "the loop's max: how many batches there may be")
	return command
}

// newIssueTemplateCommand hands a planner the issue template its tasks are
// written in.
func newIssueTemplateCommand(options *commandOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "issue-template <name>",
		Short: "Write a GitHub issue template's body to issue-template.md, for a planner to follow, inside a step",
		Long: "Read the issue template <name> and write its body to issue-template.md in the control directory. A bare " +
			"name (feature, bug_report.yml) is the checked-out repository's template of that file name in " +
			".github/ISSUE_TEMPLATE, or else the shared prompt prompts/<name>.md, which you edit in Settings → Pipelines " +
			"and agents; prompts/<name> is only the shared prompt, and any other path is a file in the repository. A " +
			"Markdown template's body is written as it is; an issue form's fields become the \"### <label>\" sections " +
			"GitHub files a form as. A planner writes each task's text in those sections, and machinist file-issues " +
			"--template files them with the template's title prefix, labels and assignees.",
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			control, err := controlDirectory("issue-template")
			if err != nil {
				return err
			}
			template, err := ship.WriteIssueTemplate(".", control, args[0])
			if err != nil {
				return err
			}
			fmt.Fprintf(options.stdout, "The plan's tasks follow %s, with the sections %s\n", template.Path, strings.Join(template.Sections, ", "))
			return nil
		},
	}
}

// newPushCommand pushes the job's branch. A push GitHub rejects fails the step
// with GitHub's answer, so a job whose work never reached GitHub fails.
func newPushCommand(options *commandOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "push",
		Short: "Push the job's branch to origin, inside a step",
		Long: "Push HEAD to origin and track it. When the push fails, the step fails and says what GitHub answered, " +
			"and the commits beyond $MACHINIST_BASE_REF (or origin/HEAD) are saved as " + protocol.PatchFile + " in the control directory, " +
			"which the job page links to, for git am. A branch with merge commits is saved as one commit of " +
			"everything it changed, so a merge's conflict resolution is kept.",
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			control, err := controlDirectory("push")
			if err != nil {
				return err
			}
			base := os.Getenv("MACHINIST_BASE_REF")
			if base == "" {
				base = protocol.DefaultBaseRef
			}
			return ship.Push(command.Context(), ship.PushOptions{
				Git:   runGit,
				Log:   options.stdout,
				Patch: filepath.Join(control, protocol.PatchFile),
				Base:  base,
			})
		},
	}
}

// newVerdictCommand prints the review's verdict, so a script step can act on
// it. It fails when review.json is missing or not valid.
func newVerdictCommand(options *commandOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "verdict",
		Short: "Print the verdict in review.json, inside a step",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			control, err := controlDirectory("verdict")
			if err != nil {
				return err
			}
			review, err := ship.ReadReview(control)
			if err != nil {
				return err
			}
			fmt.Fprintln(options.stdout, review.Verdict)
			return nil
		},
	}
}

// newGateCommand validates merge-gate.json and prints its decision, so a
// script step fails immediately when the merge-gate agent wrote no valid verdict.
// When --tripwire is set, deterministic code checks on the git diff can force
// human_review (high risk) regardless of what the LLM judge returned.
func newGateCommand(options *commandOptions) *cobra.Command {
	var tripwire bool
	var base string
	command := &cobra.Command{
		Use:   "gate",
		Short: "Validate and print the decision in merge-gate.json, inside a step",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			control, err := controlDirectory("gate")
			if err != nil {
				return err
			}
			gate, err := ship.ReadGate(control)
			if err != nil {
				return err
			}
			if tripwire {
				if !command.Flags().Changed("base") {
					if envBase := os.Getenv("MACHINIST_BASE_REF"); envBase != "" {
						base = envBase
					}
				}
				findings, err := ship.CheckTripwire(command.Context(), runGit, base)
				if err != nil {
					return err
				}
				gate, err = ship.ApplyTripwire(control, gate, findings)
				if err != nil {
					return err
				}
			}
			fmt.Fprintf(options.stdout, "%s (%s): %s\n", gate.Decision, gate.Risk, gate.Reason)
			return nil
		},
	}
	command.Flags().BoolVar(&tripwire, "tripwire", false, "enforce deterministic tripwire checks on the git diff")
	command.Flags().StringVar(&base, "base", "origin/HEAD", "base ref for tripwire diff checks")
	return command
}

func controlDirectory(command string) (string, error) {
	control := os.Getenv("MACHINIST_DIR")
	if control == "" {
		return "", errors.New("machinist " + command + " runs inside a step, where MACHINIST_DIR is set")
	}
	return control, nil
}

func runGit(ctx context.Context, stdout io.Writer, args ...string) (string, error) {
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, "git", args...)
	command.Stdout = stdout
	command.Stderr = &stderr
	err := command.Run()
	return stderr.String(), err
}

func runGH(ctx context.Context, args ...string) ([]byte, string, error) {
	var stdout, stderr bytes.Buffer
	command := exec.CommandContext(ctx, "gh", args...)
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	return stdout.Bytes(), stderr.String(), err
}
