package tickets

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// SettingTeams turns teams on ("on") or off (anything else, or unset). While
// teams are off, Machinist works as if there were none: every member sees
// every job, and trackers start work for anyone allowed.
const SettingTeams = "teams"

// ErrTeamExists is returned when another team has the name or the label.
var ErrTeamExists = errors.New("another team has that name or label")

// ErrTeamBusy is returned when a team still has jobs going, so it cannot be
// deleted.
var ErrTeamBusy = errors.New("the team has jobs that have not ended")

// InvalidTeamError is a team's name or label that cannot be used, which the
// person who gave it is to fix.
type InvalidTeamError string

func (e InvalidTeamError) Error() string { return string(e) }

// Limits on a team's name and label, so they fit a tracker's label and a
// list's column.
const (
	maxTeamNameRunes  = 80
	maxTeamLabelRunes = 50
	// MaxTeamJobsPerHour bounds a team's own hourly limit.
	MaxTeamJobsPerHour = 1000
)

// Team is a group of people who plan and pick up their own work. Its label,
// such as team:video, marks the GitHub issues and Azure Boards work items
// that are the team's, and every job is the team's whose label its issue
// carries.
type Team struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Label string `json:"label"`
	// Members are the IDs of the people in the team.
	Members []string `json:"members"`
	// JobsPerHour caps the jobs each tracker starts for the team in any
	// hour, apart from every other team's. 0 means the tracker's own
	// max_jobs_per_hour.
	JobsPerHour int       `json:"jobs_per_hour"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// HasMember says whether userID is in the team.
func (t Team) HasMember(userID string) bool {
	return userID != "" && slices.Contains(t.Members, userID)
}

// NewTeam is what CreateTeam needs.
type NewTeam struct {
	Name      string
	Label     string
	CreatedBy string
}

// TeamChange is what UpdateTeam changes: a nil field is kept.
type TeamChange struct {
	Name        *string
	Label       *string
	JobsPerHour *int
}

// TeamScope is which teams' jobs a list shows. A scope that is not
// Restricted shows every job; a restricted one shows only the jobs of
// TeamIDs, and none with no team.
type TeamScope struct {
	Restricted bool
	TeamIDs    []string
}

// Allows says whether the scope shows a job of team teamID.
func (s TeamScope) Allows(teamID string) bool {
	return !s.Restricted || (teamID != "" && slices.Contains(s.TeamIDs, teamID))
}

// TeamsEnabled says whether an admin has turned teams on.
func (s *Store) TeamsEnabled(ctx context.Context) (bool, error) {
	value, err := s.Setting(ctx, SettingTeams)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return value == "on", err
}

// SetTeamsEnabled turns teams on or off. Turning them off keeps every team.
func (s *Store) SetTeamsEnabled(ctx context.Context, on bool) error {
	if !on {
		return s.DeleteSetting(ctx, SettingTeams)
	}
	return s.SetSetting(ctx, SettingTeams, "on")
}

// CleanTeamName trims a team's name and checks it.
func CleanTeamName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", InvalidTeamError("a team needs a name")
	}
	if utf8.RuneCountInString(name) > maxTeamNameRunes {
		return "", InvalidTeamError(fmt.Sprintf("a team's name is at most %d characters", maxTeamNameRunes))
	}
	return name, nil
}

// CleanTeamLabel trims a team's label and checks that both GitHub and Azure
// Boards can use it: no commas or semicolons, which Azure Boards splits tags
// on, and short enough for a GitHub label.
func CleanTeamLabel(label string) (string, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return "", InvalidTeamError("a team needs a label, such as team:video")
	}
	if utf8.RuneCountInString(label) > maxTeamLabelRunes {
		return "", InvalidTeamError(fmt.Sprintf("a team's label is at most %d characters", maxTeamLabelRunes))
	}
	if strings.ContainsAny(label, ",;") || strings.ContainsFunc(label, func(r rune) bool { return r < ' ' }) {
		return "", InvalidTeamError("a team's label cannot hold a comma, a semicolon or a control character")
	}
	return label, nil
}

// CheckTeamJobsPerHour checks a team's hourly limit: 0, for the tracker's
// own, up to MaxTeamJobsPerHour.
func CheckTeamJobsPerHour(n int) error {
	if n < 0 || n > MaxTeamJobsPerHour {
		return InvalidTeamError(fmt.Sprintf("a team's jobs per hour is between 1 and %d, or empty for the tracker's own limit", MaxTeamJobsPerHour))
	}
	return nil
}

const teamColumns = `id,name,label,jobs_per_hour,created_by,created_at,updated_at`

func scanTeam(row interface{ Scan(...any) error }) (Team, error) {
	var team Team
	var created, updated string
	if err := row.Scan(&team.ID, &team.Name, &team.Label, &team.JobsPerHour, &team.CreatedBy, &created, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Team{}, ErrNotFound
		}
		return Team{}, err
	}
	team.CreatedAt = *parseTime(sql.NullString{String: created, Valid: true})
	team.UpdatedAt = *parseTime(sql.NullString{String: updated, Valid: true})
	team.Members = []string{}
	return team, nil
}

// Teams lists every team, by name, each with its members.
func (s *Store) Teams(ctx context.Context) ([]Team, error) {
	return teams(ctx, s.q(), ``)
}

// teams lists the teams that match where, a condition on the teams table
// with args, or every team.
func teams(ctx context.Context, q querier, where string, args ...any) ([]Team, error) {
	query := `SELECT ` + teamColumns + ` FROM teams`
	if where != "" {
		query += ` WHERE ` + where
	}
	rows, err := q.QueryContext(ctx, query+` ORDER BY LOWER(name), id`, args...)
	if err != nil {
		return nil, err
	}
	list := []Team{}
	for rows.Next() {
		team, err := scanTeam(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, team)
	}
	err = rows.Close()
	if err == nil {
		err = rows.Err()
	}
	if err != nil || len(list) == 0 {
		return list, err
	}
	index := make(map[string]int, len(list))
	for i, team := range list {
		index[team.ID] = i
	}
	members, err := q.QueryContext(ctx, `SELECT m.team_id,m.user_id FROM team_members m JOIN users u ON u.id=m.user_id ORDER BY LOWER(u.name), LOWER(u.github_login), u.id`)
	if err != nil {
		return nil, err
	}
	defer members.Close()
	for members.Next() {
		var teamID, userID string
		if err := members.Scan(&teamID, &userID); err != nil {
			return nil, err
		}
		if i, ok := index[teamID]; ok {
			list[i].Members = append(list[i].Members, userID)
		}
	}
	return list, members.Err()
}

// Team returns one team with its members, or ErrNotFound.
func (s *Store) Team(ctx context.Context, id string) (Team, error) {
	return team(ctx, s.q(), id)
}

func team(ctx context.Context, q querier, id string) (Team, error) {
	found, err := teams(ctx, q, `id=?`, id)
	if err != nil {
		return Team{}, err
	}
	if len(found) == 0 {
		return Team{}, ErrNotFound
	}
	return found[0], nil
}

// UserTeams lists the teams userID is in, by name.
func (s *Store) UserTeams(ctx context.Context, userID string) ([]Team, error) {
	if userID == "" {
		return []Team{}, nil
	}
	return teams(ctx, s.q(), `id IN (SELECT team_id FROM team_members WHERE user_id=?)`, userID)
}

// CreateTeam makes a team with no members. It returns ErrTeamExists when
// another team has the name or the label, in any case.
func (s *Store) CreateTeam(ctx context.Context, request NewTeam) (Team, error) {
	name, err := CleanTeamName(request.Name)
	if err != nil {
		return Team{}, err
	}
	label, err := CleanTeamLabel(request.Label)
	if err != nil {
		return Team{}, err
	}
	id, err := randomHex(6)
	if err != nil {
		return Team{}, err
	}
	id = "team_" + id
	var created Team
	err = s.inTx(ctx, func(q querier) error {
		if err := teamTaken(ctx, q, "", name, label); err != nil {
			return err
		}
		now := stamp(s.now())
		if _, err := q.ExecContext(ctx, `INSERT INTO teams(`+teamColumns+`) VALUES(?,?,?,?,?,?,?)`, id, name, label, 0, request.CreatedBy, now, now); err != nil {
			if isUniqueViolation(err) {
				return ErrTeamExists
			}
			return err
		}
		created, err = team(ctx, q, id)
		return err
	})
	return created, err
}

// teamTaken returns ErrTeamExists when a team other than id has name or
// label, in any case.
func teamTaken(ctx context.Context, q querier, id, name, label string) error {
	var count int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM teams WHERE id<>? AND (LOWER(name)=LOWER(?) OR LOWER(label)=LOWER(?))`, id, name, label).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return ErrTeamExists
	}
	return nil
}

// UpdateTeam renames a team, or changes its label or hourly limit.
func (s *Store) UpdateTeam(ctx context.Context, id string, change TeamChange) (Team, error) {
	var updated Team
	err := s.inTx(ctx, func(q querier) error {
		current, err := team(ctx, q, id)
		if err != nil {
			return err
		}
		name, label, perHour := current.Name, current.Label, current.JobsPerHour
		if change.Name != nil {
			if name, err = CleanTeamName(*change.Name); err != nil {
				return err
			}
		}
		if change.Label != nil {
			if label, err = CleanTeamLabel(*change.Label); err != nil {
				return err
			}
		}
		if change.JobsPerHour != nil {
			if err := CheckTeamJobsPerHour(*change.JobsPerHour); err != nil {
				return err
			}
			perHour = *change.JobsPerHour
		}
		if err := teamTaken(ctx, q, id, name, label); err != nil {
			return err
		}
		if _, err := q.ExecContext(ctx, `UPDATE teams SET name=?,label=?,jobs_per_hour=?,updated_at=? WHERE id=?`, name, label, perHour, stamp(s.now()), id); err != nil {
			if isUniqueViolation(err) {
				return ErrTeamExists
			}
			return err
		}
		updated, err = team(ctx, q, id)
		return err
	})
	return updated, err
}

// DeleteTeam removes a team and its members. It returns ErrTeamBusy while
// any of the team's jobs has not ended. The team's ended jobs keep its ID,
// so only admins see them from then on.
func (s *Store) DeleteTeam(ctx context.Context, id string) error {
	return s.inTx(ctx, func(q querier) error {
		if _, err := team(ctx, q, id); err != nil {
			return err
		}
		var active int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM tickets WHERE team_id=? AND state IN (?,?,?,?)`, id, StateWorking, StateWaiting, StatePaused, StatePRReady).Scan(&active); err != nil {
			return err
		}
		if active > 0 {
			return ErrTeamBusy
		}
		if _, err := q.ExecContext(ctx, `DELETE FROM team_members WHERE team_id=?`, id); err != nil {
			return err
		}
		_, err := q.ExecContext(ctx, `DELETE FROM teams WHERE id=?`, id)
		return err
	})
}

// AddTeamMember puts a person in a team. Adding someone already in it
// changes nothing.
func (s *Store) AddTeamMember(ctx context.Context, teamID, userID, by string) (Team, error) {
	var updated Team
	err := s.inTx(ctx, func(q querier) error {
		if _, err := team(ctx, q, teamID); err != nil {
			return err
		}
		var users int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE id=?`, userID).Scan(&users); err != nil {
			return err
		}
		if users == 0 {
			return fmt.Errorf("user %q: %w", userID, ErrNotFound)
		}
		if _, err := q.ExecContext(ctx, `INSERT INTO team_members(team_id,user_id,added_by,created_at) VALUES(?,?,?,?) ON CONFLICT DO NOTHING`, teamID, userID, by, stamp(s.now())); err != nil {
			return err
		}
		var err error
		updated, err = team(ctx, q, teamID)
		return err
	})
	return updated, err
}

// RemoveTeamMember takes a person out of a team. Removing someone not in it
// changes nothing.
func (s *Store) RemoveTeamMember(ctx context.Context, teamID, userID string) (Team, error) {
	var updated Team
	err := s.inTx(ctx, func(q querier) error {
		if _, err := team(ctx, q, teamID); err != nil {
			return err
		}
		if _, err := q.ExecContext(ctx, `DELETE FROM team_members WHERE team_id=? AND user_id=?`, teamID, userID); err != nil {
			return err
		}
		var err error
		updated, err = team(ctx, q, teamID)
		return err
	})
	return updated, err
}

// TeamOfLabels returns the team whose label is among labels, matched in any
// case. found is false when none is; err names the teams when more than one
// is, since a job belongs to one team.
func TeamOfLabels(all []Team, labels []string) (Team, bool, error) {
	var matched []Team
	for _, team := range all {
		if slices.ContainsFunc(labels, func(label string) bool { return strings.EqualFold(strings.TrimSpace(label), team.Label) }) {
			matched = append(matched, team)
		}
	}
	switch len(matched) {
	case 0:
		return Team{}, false, nil
	case 1:
		return matched[0], true, nil
	}
	names := make([]string, len(matched))
	for i, team := range matched {
		names[i] = fmt.Sprintf("%q", team.Label)
	}
	return Team{}, false, fmt.Errorf("it carries the labels of %d teams (%s); a job belongs to one team", len(matched), strings.Join(names, ", "))
}

// ActiveTicketsByTeam counts every team's jobs that have not ended. Teams
// with none are left out.
func (s *Store) ActiveTicketsByTeam(ctx context.Context) (map[string]int, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT team_id,COUNT(*) FROM tickets WHERE team_id<>'' AND state IN (?,?,?,?) GROUP BY team_id`, StateWorking, StateWaiting, StatePaused, StatePRReady)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var id string
		var count int
		if err := rows.Scan(&id, &count); err != nil {
			return nil, err
		}
		counts[id] = count
	}
	return counts, rows.Err()
}
