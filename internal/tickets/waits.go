package tickets

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/owainlewis/machinist/internal/protocol"
)

// ErrNoLongerBlocked means a job no longer needs input, or no longer waits on
// the issues it was to be run again for.
var ErrNoLongerBlocked = errors.New("the job does not need input, so it waits on nothing")

// Unblock answers a job's question itself, because every issue it waits on
// is done, and runs the job again on the same branch. It is no person's
// touch. The job must still need input and wait on exactly blockers;
// otherwise it returns ErrNoLongerBlocked. The new run sees the answer in the
// job's log. Should the job ask again, waiting on the same issues, it waits
// for a person.
func (s *Store) Unblock(ctx context.Context, ticketID, by string, blockers []int, answer Comment) (Ticket, error) {
	if len(blockers) == 0 {
		return Ticket{}, ErrNoLongerBlocked
	}
	return s.reply(ctx, ticketID, by, "", []Comment{answer}, "", blockers)
}

// SetWaitsOn sets the issues a job that needs input waits on, by a person:
// to name what it waits on when its question did not, to change it, or, with
// none, to stop waiting. It returns ErrNoLongerBlocked when the job does not need
// input. A person chose the list, so the job is run again when it is done,
// even if the same list ran it once already.
func (s *Store) SetWaitsOn(ctx context.Context, ticketID, by string, numbers []int) (Ticket, error) {
	if len(numbers) > protocol.MaxWaitsOn {
		return Ticket{}, fmt.Errorf("%w: a job waits on at most %d issues", ErrInvalidWaitsOn, protocol.MaxWaitsOn)
	}
	var clean []int
	for _, number := range numbers {
		if number <= 0 {
			return Ticket{}, fmt.Errorf("%w: %d is not an issue number", ErrInvalidWaitsOn, number)
		}
		if !slices.Contains(clean, number) {
			clean = append(clean, number)
		}
	}
	var ticket Ticket
	err := s.inTx(ctx, func(tx querier) error {
		var err error
		if ticket, err = s.loadTicketForUpdate(ctx, tx, ticketID); err != nil {
			return err
		}
		if ticket.State != StateNeedsInput {
			return ErrNoLongerBlocked
		}
		if joinNumbers(ticket.WaitsOn) == joinNumbers(clean) && len(ticket.WaitsOnRestarted) == 0 {
			return nil
		}
		now := s.now()
		if _, err = tx.ExecContext(ctx, `UPDATE tickets SET waits_on=?,waits_on_restarted='',updated_at=? WHERE id=?`, joinNumbers(clean), stamp(now), ticketID); err != nil {
			return err
		}
		if err = insertEntry(ctx, tx, ticketID, EntryComment, by, waitsOnNote(clean), nil, now); err != nil {
			return err
		}
		ticket, err = loadTicket(ctx, tx, ticketID)
		return err
	})
	return ticket, err
}

// ErrInvalidWaitsOn is a list of issues a job cannot wait on.
var ErrInvalidWaitsOn = errors.New("invalid waits_on")

// waitsOnNote is what the job's log says when a person sets what it waits on.
func waitsOnNote(numbers []int) string {
	if len(numbers) == 0 {
		return "Stopped waiting. The job waits for a person's answer."
	}
	return fmt.Sprintf("Waits on %s. Machinist runs the job again once %s done.", HashNumbers(numbers), plural(len(numbers), "it is", "they are"))
}

// HashNumbers writes issue numbers as "#1, #2 and #3".
func HashNumbers(numbers []int) string {
	parts := make([]string, len(numbers))
	for i, number := range numbers {
		parts[i] = fmt.Sprintf("#%d", number)
	}
	if len(parts) < 2 {
		return strings.Join(parts, "")
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// WaitingTickets lists the jobs of source that need input and wait on
// issues, other than those the same issues already ran again once, oldest
// first.
func (s *Store) WaitingTickets(ctx context.Context, source string) ([]Ticket, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT `+ticketColumns+` FROM tickets WHERE source=? AND state=? AND COALESCE(waits_on,'')<>'' AND COALESCE(waits_on,'')<>COALESCE(waits_on_restarted,'') ORDER BY seq, id`, source, StateNeedsInput)
	if err != nil {
		return nil, err
	}
	return scanTickets(rows)
}

// How far along an issue a job waits on is, as BlockerStates reads it.
const (
	// BlockerWaiting: a plan filed it, and it waits on issues of its own.
	BlockerWaiting = "waiting"
	// BlockerWorking: its job has started and has no open pull request yet.
	BlockerWorking = "working"
	// BlockerPROpen: its job has a pull request open.
	BlockerPROpen = "pr_open"
	// BlockerDone: it is closed, or its pull request merged.
	BlockerDone = "done"
)

// BlockerStates reads how far along each issue of repo is, by number, from
// the plans that filed them and their jobs. An issue no plan filed is left
// out: only its tracker knows.
func (s *Store) BlockerStates(ctx context.Context, repo string, numbers []int) (map[string]string, error) {
	states := map[string]string{}
	for _, number := range numbers {
		var state, ticketID string
		err := s.q().QueryRowContext(ctx, `SELECT state,ticket_id FROM planned_issues WHERE LOWER(repo)=LOWER(?) AND number=?`, repo, number).Scan(&state, &ticketID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		key := strconv.Itoa(number)
		switch state {
		case PlannedDone:
			states[key] = BlockerDone
		case PlannedWaiting:
			states[key] = BlockerWaiting
		default:
			states[key] = BlockerWorking
			if ticketID == "" {
				continue
			}
			var prState string
			err := s.q().QueryRowContext(ctx, `SELECT COALESCE(pr_state,'') FROM tickets WHERE id=?`, ticketID).Scan(&prState)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			switch prState {
			case PROpen:
				states[key] = BlockerPROpen
			case PRMerged:
				states[key] = BlockerDone
			}
		}
	}
	return states, nil
}
