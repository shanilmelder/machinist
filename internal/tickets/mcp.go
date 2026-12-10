package tickets

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/protocol"
)

// The states of an MCP server's discovery: no runner is asked to list its
// tools, one is waiting to be, or one is listing them.
const (
	DiscoveryIdle    = "idle"
	DiscoveryPending = "pending"
	DiscoveryRunning = "running"
)

// MCPDiscovery is what Machinist knows of an MCP server's tools: the last list
// a runner found, and any request to list them again.
type MCPDiscovery struct {
	Server string `json:"server"`
	// State is idle, pending or running. RequestBody is the server as it was
	// when its tools were last asked for, and Runner the runner listing them.
	State       string     `json:"state"`
	RequestBody string     `json:"-"`
	Runner      string     `json:"runner,omitempty"`
	RequestedAt *time.Time `json:"requested_at,omitempty"`
	ClaimedAt   *time.Time `json:"claimed_at,omitempty"`
	// Error is why the last attempt failed, until one succeeds.
	Error string `json:"error,omitempty"`
	// Tools are the tools last found, ToolsBody the server as it was then,
	// ToolsRunner the runner that found them and ToolsAt when.
	Tools       []protocol.MCPTool `json:"tools"`
	ToolsBody   string             `json:"-"`
	ToolsRunner string             `json:"tools_runner,omitempty"`
	ToolsAt     *time.Time         `json:"tools_at,omitempty"`
}

// RequestMCPDiscovery asks for a runner to list a server's tools, as body
// defines it. The tools found before stay until new ones are.
func (s *Store) RequestMCPDiscovery(ctx context.Context, server, body string) error {
	now := stamp(s.now())
	_, err := s.q().ExecContext(ctx, `INSERT INTO mcp_discoveries(server,request_body,state,runner,requested_at,claimed_at,error) VALUES(?,?,?,'',?,NULL,'')
  ON CONFLICT(server) DO UPDATE SET request_body=excluded.request_body,state=excluded.state,runner='',requested_at=excluded.requested_at,claimed_at=NULL,error=''`,
		server, body, DiscoveryPending, now)
	return err
}

// ClaimMCPDiscovery gives a runner the oldest server waiting to have its
// tools listed that canRun says it can reach, or a listing another runner
// claimed before abandonedBefore and never finished. It returns nil when there
// is none.
func (s *Store) ClaimMCPDiscovery(ctx context.Context, runner string, abandonedBefore time.Time, canRun func(server, body string) bool) (*MCPDiscovery, error) {
	var claimed *MCPDiscovery
	err := s.inTx(ctx, func(tx querier) error {
		rows, err := tx.QueryContext(ctx, `SELECT server,request_body,state,claimed_at FROM mcp_discoveries
  WHERE state=? OR (state=? AND claimed_at<?) ORDER BY requested_at, server`+s.forUpdate(), DiscoveryPending, DiscoveryRunning, stamp(abandonedBefore))
		if err != nil {
			return err
		}
		var found *MCPDiscovery
		for rows.Next() {
			var candidate MCPDiscovery
			var claimedAt sql.NullString
			if err := rows.Scan(&candidate.Server, &candidate.RequestBody, &candidate.State, &claimedAt); err != nil {
				rows.Close()
				return err
			}
			if canRun(candidate.Server, candidate.RequestBody) {
				found = &candidate
				break
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil || found == nil {
			return err
		}
		now := s.now()
		if _, err := tx.ExecContext(ctx, `UPDATE mcp_discoveries SET state=?,runner=?,claimed_at=? WHERE server=?`, DiscoveryRunning, runner, stamp(now), found.Server); err != nil {
			return err
		}
		found.State, found.Runner, found.ClaimedAt = DiscoveryRunning, runner, &now
		claimed = found
		return nil
	})
	return claimed, err
}

// ErrDiscoveryNotClaimed means a runner reported tools for a listing it does
// not hold: another runner took it over, or the server changed since.
var ErrDiscoveryNotClaimed = errors.New("this runner is not listing that server's tools")

// FinishMCPDiscovery records what a runner found: the server's tools, or why
// it could not list them.
func (s *Store) FinishMCPDiscovery(ctx context.Context, runner string, result protocol.MCPDiscoveryResult) error {
	var outcome sql.Result
	var err error
	if result.Error != "" {
		outcome, err = s.q().ExecContext(ctx, `UPDATE mcp_discoveries SET state=?,runner='',claimed_at=NULL,error=? WHERE server=? AND state=? AND runner=? AND request_body=?`,
			DiscoveryIdle, result.Error, result.Server, DiscoveryRunning, runner, result.Body)
	} else {
		tools, marshalErr := json.Marshal(orNoTools(result.Tools))
		if marshalErr != nil {
			return marshalErr
		}
		outcome, err = s.q().ExecContext(ctx, `UPDATE mcp_discoveries SET state=?,runner='',claimed_at=NULL,error='',tools=?,tools_body=?,tools_runner=?,tools_at=? WHERE server=? AND state=? AND runner=? AND request_body=?`,
			DiscoveryIdle, string(tools), result.Body, runner, stamp(s.now()), result.Server, DiscoveryRunning, runner, result.Body)
	}
	if err != nil {
		return err
	}
	if changed, err := outcome.RowsAffected(); err != nil {
		return err
	} else if changed == 0 {
		return ErrDiscoveryNotClaimed
	}
	return nil
}

func orNoTools(tools []protocol.MCPTool) []protocol.MCPTool {
	if tools == nil {
		return []protocol.MCPTool{}
	}
	return tools
}

// MCPDiscoveries returns what is known of every server's tools, by server.
func (s *Store) MCPDiscoveries(ctx context.Context) (map[string]MCPDiscovery, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT server,request_body,state,runner,requested_at,claimed_at,error,tools,tools_body,tools_runner,tools_at FROM mcp_discoveries`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	discoveries := map[string]MCPDiscovery{}
	for rows.Next() {
		var discovery MCPDiscovery
		var requestedAt, claimedAt, toolsAt sql.NullString
		var tools string
		if err := rows.Scan(&discovery.Server, &discovery.RequestBody, &discovery.State, &discovery.Runner, &requestedAt, &claimedAt, &discovery.Error, &tools, &discovery.ToolsBody, &discovery.ToolsRunner, &toolsAt); err != nil {
			return nil, err
		}
		discovery.RequestedAt, discovery.ClaimedAt, discovery.ToolsAt = parseTime(requestedAt), parseTime(claimedAt), parseTime(toolsAt)
		discovery.Tools = []protocol.MCPTool{}
		if tools != "" {
			if err := json.Unmarshal([]byte(tools), &discovery.Tools); err != nil {
				return nil, err
			}
		}
		discoveries[discovery.Server] = discovery
	}
	return discoveries, rows.Err()
}

// RecordRunnerEnv stores the names of the environment variables a runner
// gives its steps. It never sees their values.
func (s *Store) RecordRunnerEnv(ctx context.Context, name string, env []string) error {
	_, err := s.q().ExecContext(ctx, `UPDATE runners SET env=?,last_contact=? WHERE name=?`, strings.Join(env, ","), stamp(s.now()), name)
	return err
}
