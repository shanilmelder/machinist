package ship

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/owainlewis/machinist/internal/protocol"
)

// PlanTeams is which teams a plan's tasks may be for, while teams are on.
type PlanTeams struct {
	// Labels are every team's label, from $MACHINIST_TEAM_LABELS. With
	// none, teams are off, and a task's "Team:" line is not read.
	Labels []string
	// Default is the label of the team whose job wrote the plan, from
	// $MACHINIST_TEAM_LABEL: a task with no "Team:" line is its. It is
	// empty for a job of no team.
	Default string
}

// PlanTeamsFromEnv reads the teams a step's job knows of.
func PlanTeamsFromEnv() PlanTeams {
	return PlanTeams{Labels: protocol.ParsePlanTeams(os.Getenv("MACHINIST_TEAM_LABELS")), Default: strings.TrimSpace(os.Getenv("MACHINIST_TEAM_LABEL"))}
}

// On says whether teams are on.
func (t PlanTeams) On() bool {
	return len(t.Labels) > 0
}

// resolve gives each task the label of the team it is for, as the team
// spells it: its "Team:" line's, or else the plan's team's. It fails on a
// "Team:" line that names no team, so a plan that would file work for nobody
// fails before its gate. While teams are off, every task is no team's.
func (t PlanTeams) resolve(tasks []Task) error {
	var unknown []string
	for index := range tasks {
		task := &tasks[index]
		for _, tag := range task.Tags {
			if slices.ContainsFunc(t.Labels, func(label string) bool { return strings.EqualFold(label, tag) }) {
				return fmt.Errorf("task %d tags %q, a team's label; name its team on a \"Team:\" line instead", task.Number, tag)
			}
		}
		if !t.On() {
			// A control plane from before teams had tasks: every task is
			// the plan's team's.
			task.Team = t.Default
			continue
		}
		if task.Team == "" {
			task.Team = t.Default
			continue
		}
		at := slices.IndexFunc(t.Labels, func(label string) bool { return strings.EqualFold(label, task.Team) })
		if at < 0 {
			unknown = append(unknown, fmt.Sprintf("task %d is for %q", task.Number, task.Team))
			continue
		}
		task.Team = t.Labels[at]
	}
	if len(unknown) > 0 {
		return fmt.Errorf("%s, which is no team's label; the teams' labels are %s", strings.Join(unknown, ", "), quoteAll(t.Labels))
	}
	return nil
}

// teamsOf are the labels of the teams tasks are for, in the order they first
// come.
func teamsOf(tasks []Task) []string {
	var labels []string
	for _, task := range tasks {
		if task.Team != "" && !slices.Contains(labels, task.Team) {
			labels = append(labels, task.Team)
		}
	}
	return labels
}

// teamsLine says which tasks are each team's, and who approves them.
func teamsLine(tasks []Task) string {
	labels := teamsOf(tasks)
	if len(labels) == 0 {
		return ""
	}
	var parts []string
	for _, label := range labels {
		var numbers []string
		for _, task := range tasks {
			if task.Team == label {
				numbers = append(numbers, fmt.Sprint(task.Number))
			}
		}
		parts = append(parts, fmt.Sprintf("%s (%s %s)", label, plural(len(numbers), "task", "tasks"), strings.Join(numbers, ", ")))
	}
	return fmt.Sprintf("Teams: %s. A person of each of these teams approves, or an admin.", strings.Join(parts, "; "))
}
