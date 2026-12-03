package tickets

import (
	"context"
	"errors"
	"strconv"
	"time"
)

// The kinds of thing the factory holds.
const (
	FactoryPipeline = "pipeline"
	FactoryAgent    = "agent"
	// FactoryFile is a script or shared prompt, named by its path, such as
	// scripts/checkout.sh or prompts/merge-policy.md.
	FactoryFile = "file"
)

// ErrFactoryChanged is returned when the factory changed after the revision a
// write was made against.
var ErrFactoryChanged = errors.New("the pipelines were changed by someone else; reload and try again")

// FactoryItem is one pipeline, agent, script or prompt. The store keeps its
// body as the factory package gives it, and does not read it.
type FactoryItem struct {
	Kind string `json:"-"`
	Name string `json:"name"`
	Body string `json:"-"`
	// Version counts the writes to this item, so an editor can tell that
	// someone else saved it since they opened it.
	Version   int64     `json:"version"`
	UpdatedBy string    `json:"updated_by,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Factory is everything the factory holds.
type Factory struct {
	// Revision counts the writes to the factory. Every control plane builds
	// from the latest, and a write is made against the one it read.
	Revision        int64
	Imported        bool
	DefaultPipeline string
	Items           []FactoryItem
}

// FactoryWrite is one change to the factory, made all at once.
type FactoryWrite struct {
	// Revision is the revision the change was made against.
	Revision int64
	Actor    string
	Put      []FactoryItem
	Delete   []FactoryItem
	// DefaultPipeline, when set, becomes the default pipeline.
	DefaultPipeline *string
	// RenamePipelines points automations at a pipeline's new name, by old name.
	RenamePipelines map[string]string
	// Imported marks the factory as imported, so it is never imported again.
	Imported bool
}

const factoryItemColumns = `kind,name,body,version,updated_by,updated_at`

// Factory reads everything the factory holds.
func (s *Store) Factory(ctx context.Context) (Factory, error) {
	var factory Factory
	err := s.inTxReadOnly(ctx, func(q querier) error {
		state, err := factoryState(ctx, q)
		if err != nil {
			return err
		}
		factory.Revision, _ = strconv.ParseInt(state["revision"], 10, 64)
		factory.Imported = state["imported_at"] != ""
		factory.DefaultPipeline = state["default_pipeline"]
		rows, err := q.QueryContext(ctx, `SELECT `+factoryItemColumns+` FROM factory_items ORDER BY kind,name`)
		if err != nil {
			return err
		}
		defer rows.Close()
		factory.Items = []FactoryItem{}
		for rows.Next() {
			var item FactoryItem
			var updated string
			if err := rows.Scan(&item.Kind, &item.Name, &item.Body, &item.Version, &item.UpdatedBy, &updated); err != nil {
				return err
			}
			if at, err := time.Parse(time.RFC3339Nano, updated); err == nil {
				item.UpdatedAt = at
			}
			factory.Items = append(factory.Items, item)
		}
		return rows.Err()
	})
	return factory, err
}

// FactoryRevision is the factory's revision, which every write moves on.
func (s *Store) FactoryRevision(ctx context.Context) (int64, error) {
	var value string
	if err := s.q().QueryRowContext(ctx, `SELECT value FROM factory_state WHERE key='revision'`).Scan(&value); err != nil {
		return 0, err
	}
	return strconv.ParseInt(value, 10, 64)
}

// WriteFactory makes a change to the factory and returns its new revision. It
// returns ErrFactoryChanged when another change came first.
func (s *Store) WriteFactory(ctx context.Context, write FactoryWrite) (int64, error) {
	next := write.Revision + 1
	err := s.inTx(ctx, func(q querier) error {
		result, err := q.ExecContext(ctx, `UPDATE factory_state SET value=? WHERE key='revision' AND value=?`,
			strconv.FormatInt(next, 10), strconv.FormatInt(write.Revision, 10))
		if err != nil {
			return err
		}
		if changed, err := result.RowsAffected(); err != nil {
			return err
		} else if changed == 0 {
			return ErrFactoryChanged
		}
		now := stamp(s.now())
		for _, item := range write.Delete {
			if _, err := q.ExecContext(ctx, `DELETE FROM factory_items WHERE kind=? AND name=?`, item.Kind, item.Name); err != nil {
				return err
			}
		}
		for _, item := range write.Put {
			if _, err := q.ExecContext(ctx, `INSERT INTO factory_items(kind,name,body,version,updated_by,created_at,updated_at) VALUES(?,?,?,1,?,?,?)
ON CONFLICT(kind,name) DO UPDATE SET body=excluded.body,version=factory_items.version+1,updated_by=excluded.updated_by,updated_at=excluded.updated_at`,
				item.Kind, item.Name, item.Body, write.Actor, now, now); err != nil {
				return err
			}
		}
		for old, renamed := range write.RenamePipelines {
			if _, err := q.ExecContext(ctx, `UPDATE automations SET preset=?,updated_at=? WHERE preset=?`, renamed, now, old); err != nil {
				return err
			}
		}
		if write.DefaultPipeline != nil {
			if err := setFactoryState(ctx, q, "default_pipeline", *write.DefaultPipeline); err != nil {
				return err
			}
		}
		if write.Imported {
			if err := setFactoryState(ctx, q, "imported_at", now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return next, nil
}

func factoryState(ctx context.Context, q querier) (map[string]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT key,value FROM factory_state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	state := map[string]string{}
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		state[key] = value
	}
	return state, rows.Err()
}

func setFactoryState(ctx context.Context, q querier, key, value string) error {
	_, err := q.ExecContext(ctx, `INSERT INTO factory_state(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}
