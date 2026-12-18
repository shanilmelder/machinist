package protocol

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// PlanTeamsOutput is the step output in which `machinist plan-summary` lists
// the labels of the teams a plan's tasks are for, separated by commas. A
// person of each of those teams, or an admin, approves the plan at its gate.
const PlanTeamsOutput = "plan_teams"

// FiledIssueTeamsOutput is the step output in which `machinist file-issues`
// says which team each issue it filed is for: entries separated by
// semicolons, each an issue number, "=", and the team's label, such as
// "12=team:video;13=team:web". A team's label holds no comma or semicolon.
const FiledIssueTeamsOutput = "filed_issue_teams"

// maxFiledIssueTeamsParts caps the outputs the list spreads over.
const maxFiledIssueTeamsParts = 8

// FormatPlanTeams writes labels as the plan_teams output.
func FormatPlanTeams(labels []string) string {
	return strings.Join(labels, ",")
}

// ParsePlanTeams reads a plan_teams output: the teams' labels, each once.
func ParsePlanTeams(value string) []string {
	var labels []string
	for _, label := range strings.Split(value, ",") {
		label = strings.TrimSpace(label)
		if label != "" && !slices.ContainsFunc(labels, func(have string) bool { return strings.EqualFold(have, label) }) {
			labels = append(labels, label)
		}
	}
	return labels
}

// FiledIssueTeamsOutputs writes the team of each issue as the
// filed_issue_teams outputs, in issue order. A list longer than one output's
// value spreads over filed_issue_teams, filed_issue_teams_2 and on.
func FiledIssueTeamsOutputs(teams map[int]string) map[string]string {
	outputs := map[string]string{}
	var part strings.Builder
	flush := func() {
		if part.Len() == 0 {
			return
		}
		name := FiledIssueTeamsOutput
		if len(outputs) > 0 {
			name = fmt.Sprintf("%s_%d", FiledIssueTeamsOutput, len(outputs)+1)
		}
		outputs[name] = part.String()
		part.Reset()
	}
	numbers := make([]int, 0, len(teams))
	for number, label := range teams {
		if strings.TrimSpace(label) != "" {
			numbers = append(numbers, number)
		}
	}
	slices.Sort(numbers)
	for _, number := range numbers {
		entry := strconv.Itoa(number) + "=" + strings.TrimSpace(teams[number])
		if part.Len() > 0 && part.Len()+1+len(entry) > filedIssuesPartBytes {
			flush()
		}
		if part.Len() > 0 {
			part.WriteByte(';')
		}
		part.WriteString(entry)
	}
	flush()
	return outputs
}

// ParseFiledIssueTeams reads a step's filed_issue_teams outputs back into
// each issue's team label. An entry that does not read is left out: the
// issue is then the plan's team's.
func ParseFiledIssueTeams(outputs map[string]string) map[int]string {
	teams := map[int]string{}
	first, ok := outputs[FiledIssueTeamsOutput]
	if !ok {
		return teams
	}
	parts := []string{first}
	for index := 2; index <= maxFiledIssueTeamsParts; index++ {
		part, found := outputs[fmt.Sprintf("%s_%d", FiledIssueTeamsOutput, index)]
		if !found {
			break
		}
		parts = append(parts, part)
	}
	for _, entry := range strings.Split(strings.Join(parts, ";"), ";") {
		number, label, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		parsed, err := issueNumber(strings.TrimSpace(number))
		label = strings.TrimSpace(label)
		if err != nil || label == "" {
			continue
		}
		teams[parsed] = label
	}
	return teams
}
