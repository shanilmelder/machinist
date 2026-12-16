package tickets

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrProjectExists is returned when a repository already has a project. A
// repository belongs to at most one project, so every job can be matched to
// its project by repository.
var ErrProjectExists = errors.New("the repository already has a project")

// ProjectCreatedByUpgrade is who made the projects that adopt jobs and
// automations from before projects existed.
const ProjectCreatedByUpgrade = "upgrade"

// maxProjectIDLength keeps project IDs short enough for URLs and logs.
const maxProjectIDLength = 48

// Project is a named piece of work on one repository. Every job belongs to a
// project. Its ID is made from the name when it is created and never changes,
// so links and API callers keep working after a rename.
type Project struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Repo        string `json:"repo"`
	Description string `json:"description"`
	// Image, when set, is the container image the project's jobs run in,
	// instead of the runner's own. Only a Docker runner that allows it
	// takes them.
	Image     string    `json:"image"`
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// NewProject is what CreateProject needs.
type NewProject struct {
	Name        string
	Repo        string
	Description string
	Image       string
	CreatedBy   string
}

const projectColumns = `id,name,repo,description,image,created_by,created_at,updated_at`

func scanProject(row interface{ Scan(...any) error }) (Project, error) {
	var project Project
	var created, updated string
	if err := row.Scan(&project.ID, &project.Name, &project.Repo, &project.Description, &project.Image, &project.CreatedBy, &created, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Project{}, ErrNotFound
		}
		return Project{}, err
	}
	if at, err := time.Parse(time.RFC3339Nano, created); err == nil {
		project.CreatedAt = at
	}
	if at, err := time.Parse(time.RFC3339Nano, updated); err == nil {
		project.UpdatedAt = at
	}
	return project, nil
}

// Projects lists every project, by name.
func (s *Store) Projects(ctx context.Context) ([]Project, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT `+projectColumns+` FROM projects ORDER BY LOWER(name), id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	projects := []Project{}
	for rows.Next() {
		project, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		projects = append(projects, project)
	}
	return projects, rows.Err()
}

// Project returns one project, or ErrNotFound.
func (s *Store) Project(ctx context.Context, id string) (Project, error) {
	return scanProject(s.q().QueryRowContext(ctx, `SELECT `+projectColumns+` FROM projects WHERE id=?`, id))
}

// ProjectForRepo returns the project that works on repo, matched without
// regard to case, or ErrNotFound.
func (s *Store) ProjectForRepo(ctx context.Context, repo string) (Project, error) {
	return projectForRepo(ctx, s.q(), repo)
}

func projectForRepo(ctx context.Context, q querier, repo string) (Project, error) {
	return scanProject(q.QueryRowContext(ctx, `SELECT `+projectColumns+` FROM projects WHERE LOWER(repo)=LOWER(?)`, repo))
}

// CreateProject makes a project. Its ID is made from the name, with -2, -3 and
// so on added when another project has it. It returns ErrProjectExists when
// the repository already has a project.
func (s *Store) CreateProject(ctx context.Context, request NewProject) (Project, error) {
	name := strings.TrimSpace(request.Name)
	repo := strings.TrimSpace(request.Repo)
	if name == "" {
		return Project{}, errors.New("a project needs a name")
	}
	if repo == "" {
		return Project{}, errors.New("a project needs a repository")
	}
	var project Project
	err := s.inTx(ctx, func(q querier) error {
		if _, err := projectForRepo(ctx, q, repo); err == nil {
			return ErrProjectExists
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		id, err := freeProjectID(ctx, q, ProjectID(name))
		if err != nil {
			return err
		}
		now := stamp(s.now())
		if _, err := q.ExecContext(ctx, `INSERT INTO projects(`+projectColumns+`) VALUES(?,?,?,?,?,?,?,?)`,
			id, name, repo, strings.TrimSpace(request.Description), strings.TrimSpace(request.Image), request.CreatedBy, now, now); err != nil {
			if isUniqueViolation(err) {
				return ErrProjectExists
			}
			return err
		}
		project, err = scanProject(q.QueryRowContext(ctx, `SELECT `+projectColumns+` FROM projects WHERE id=?`, id))
		return err
	})
	return project, err
}

// UpdateProject renames a project and replaces its description and image. Its
// ID and repository never change.
func (s *Store) UpdateProject(ctx context.Context, id, name, description, image string) (Project, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Project{}, errors.New("a project needs a name")
	}
	result, err := s.q().ExecContext(ctx, `UPDATE projects SET name=?,description=?,image=?,updated_at=? WHERE id=?`, name, strings.TrimSpace(description), strings.TrimSpace(image), stamp(s.now()), id)
	if err != nil {
		return Project{}, err
	}
	if changed, err := result.RowsAffected(); err != nil {
		return Project{}, err
	} else if changed == 0 {
		return Project{}, ErrNotFound
	}
	return s.Project(ctx, id)
}

// ProjectImages maps each project that names an image to it.
func (s *Store) ProjectImages(ctx context.Context) (map[string]string, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT id,image FROM projects WHERE image<>''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	images := map[string]string{}
	for rows.Next() {
		var id, image string
		if err := rows.Scan(&id, &image); err != nil {
			return nil, err
		}
		images[id] = image
	}
	return images, rows.Err()
}

// DeleteProject removes a project. Jobs that belonged to it keep its ID, so
// their history still says where they came from.
func (s *Store) DeleteProject(ctx context.Context, id string) error {
	result, err := s.q().ExecContext(ctx, `DELETE FROM projects WHERE id=?`, id)
	if err != nil {
		return err
	}
	if removed, err := result.RowsAffected(); err != nil {
		return err
	} else if removed == 0 {
		return ErrNotFound
	}
	return nil
}

// ActiveTicketsInProject counts a project's jobs that have not ended.
func (s *Store) ActiveTicketsInProject(ctx context.Context, id string) (int, error) {
	var count int
	err := s.q().QueryRowContext(ctx, `SELECT COUNT(*) FROM tickets WHERE project_id=? AND state IN (?,?,?,?)`, id, StateWorking, StateWaiting, StatePaused, StatePRReady).Scan(&count)
	return count, err
}

// ActiveTicketsByProject counts every project's jobs that have not ended.
// Projects with none are left out.
func (s *Store) ActiveTicketsByProject(ctx context.Context) (map[string]int, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT project_id,COUNT(*) FROM tickets WHERE project_id<>'' AND state IN (?,?,?,?) GROUP BY project_id`, StateWorking, StateWaiting, StatePaused, StatePRReady)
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

// ProjectID makes a project ID from a name: lower case letters and digits,
// with single dashes between words. A name with neither becomes "project".
func ProjectID(name string) string {
	var id strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if id.Len() >= maxProjectIDLength {
			break
		}
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			dash = true
			continue
		}
		if dash && id.Len() > 0 {
			id.WriteByte('-')
		}
		id.WriteRune(r)
		dash = false
	}
	slug := strings.TrimRight(id.String(), "-")
	if slug == "" {
		return "project"
	}
	return slug
}

// freeProjectID returns base, or base-2, base-3 and so on, whichever no
// project has yet.
func freeProjectID(ctx context.Context, q querier, base string) (string, error) {
	for n := 1; ; n++ {
		id := base
		if n > 1 {
			id = fmt.Sprintf("%s-%d", base, n)
		}
		var taken int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM projects WHERE id=?`, id).Scan(&taken); err != nil {
			return "", err
		}
		if taken == 0 {
			return id, nil
		}
	}
}

// adoptExistingWork gives jobs and automations from before projects existed a
// project: one per repository, named after it, made by "upgrade". Jobs that
// already have a project are left alone, so it does nothing once done.
func (s *Store) adoptExistingWork(ctx context.Context) error {
	rows, err := s.q().QueryContext(ctx, `SELECT repo FROM tickets WHERE project_id='' UNION SELECT repo FROM automations`)
	if err != nil {
		return err
	}
	var repos []string
	for rows.Next() {
		var repo string
		if err := rows.Scan(&repo); err != nil {
			rows.Close()
			return err
		}
		repos = append(repos, repo)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, repo := range repos {
		project, err := s.ProjectForRepo(ctx, repo)
		if errors.Is(err, ErrNotFound) {
			name := repo
			if _, after, ok := strings.Cut(repo, "/"); ok && after != "" {
				name = after
			}
			project, err = s.CreateProject(ctx, NewProject{Name: name, Repo: repo, CreatedBy: ProjectCreatedByUpgrade})
			if errors.Is(err, ErrProjectExists) {
				project, err = s.ProjectForRepo(ctx, repo)
			}
		}
		if err != nil {
			return fmt.Errorf("give %s a project: %w", repo, err)
		}
		if _, err := s.q().ExecContext(ctx, `UPDATE tickets SET project_id=? WHERE project_id='' AND LOWER(repo)=LOWER(?)`, project.ID, repo); err != nil {
			return err
		}
	}
	return nil
}
