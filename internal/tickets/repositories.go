package tickets

import (
	"context"
	"time"
)

// Repository is a repository someone connected in the web app. Repositories
// in config.yaml are connected too, but they live in the file, not here.
type Repository struct {
	Repo    string    `json:"repo"`
	AddedBy string    `json:"added_by"`
	AddedAt time.Time `json:"added_at"`
}

// Repositories lists the repositories connected in the web app, by name.
func (s *Store) Repositories(ctx context.Context) ([]Repository, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT repo,added_by,added_at FROM repositories ORDER BY LOWER(repo), repo`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	repositories := []Repository{}
	for rows.Next() {
		var repository Repository
		var added string
		if err := rows.Scan(&repository.Repo, &repository.AddedBy, &added); err != nil {
			return nil, err
		}
		if at, err := time.Parse(time.RFC3339Nano, added); err == nil {
			repository.AddedAt = at
		}
		repositories = append(repositories, repository)
	}
	return repositories, rows.Err()
}

// AddRepository connects a repository. Adding one that is already there does
// nothing.
func (s *Store) AddRepository(ctx context.Context, repo, by string) error {
	_, err := s.q().ExecContext(ctx, `INSERT INTO repositories(repo,added_by,added_at) VALUES(?,?,?) ON CONFLICT DO NOTHING`, repo, by, stamp(s.now()))
	return err
}

// RemoveRepository disconnects a repository added in the web app. It reports
// whether there was one to remove.
func (s *Store) RemoveRepository(ctx context.Context, repo string) (bool, error) {
	result, err := s.q().ExecContext(ctx, `DELETE FROM repositories WHERE LOWER(repo)=LOWER(?)`, repo)
	if err != nil {
		return false, err
	}
	removed, err := result.RowsAffected()
	return removed > 0, err
}
