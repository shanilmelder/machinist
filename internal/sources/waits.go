package sources

import (
	"context"
	"errors"
	"fmt"

	"github.com/owainlewis/machinist/internal/tickets"
)

// unblock runs again each job of this tracker whose question waits on issues
// that are all done now, answering the question itself. It follows plans
// first in the same poll, so an issue that closed in it counts. A job runs
// again once for the same issues: asked again, it waits for a person.
func (p *Poller) unblock(ctx context.Context) error {
	reader, ok := p.Tracker.(issueReader)
	if !ok {
		return nil
	}
	name := p.Tracker.Name()
	jobs, err := p.Store.WaitingTickets(ctx, name)
	if err != nil {
		return err
	}
	var failures []error
	for _, job := range jobs {
		blocked := false
		for _, number := range job.WaitsOn {
			done, err := p.issueDone(ctx, reader, job.Repo, number)
			if err != nil {
				failures = append(failures, fmt.Errorf("job %s: #%d: %w", job.ID, number, err))
				blocked = true
				break
			}
			if !done {
				blocked = true
				break
			}
		}
		if blocked {
			continue
		}
		if ok, why := p.allow(ctx, job.TeamID); !ok {
			// Only this job's team is at its cap; other teams' jobs still
			// run again.
			fmt.Fprintf(p.log(), "machinist: %s job %s waits: %s\n", name, job.ID, why)
			continue
		}
		_, err := p.Store.Unblock(ctx, job.ID, name, job.WaitsOn, tickets.Comment{Body: unblockedAnswer(job.WaitsOn)})
		switch {
		case errors.Is(err, tickets.ErrStillWorking), errors.Is(err, tickets.ErrNoLongerBlocked):
			// A person answered, or another run of the issue is going; the
			// next poll looks again.
			p.unallow(job.TeamID)
		case err != nil:
			p.unallow(job.TeamID)
			failures = append(failures, fmt.Errorf("job %s: %w", job.ID, err))
		default:
			fmt.Fprintf(p.log(), "machinist: %s job %s: %s done; running it again\n", name, job.ID, tickets.HashNumbers(job.WaitsOn))
		}
	}
	return errors.Join(failures...)
}

// unblockedAnswer is Machinist's answer to a question that waited on issues
// that are done now.
func unblockedAnswer(numbers []int) string {
	verb := "is"
	if len(numbers) > 1 {
		verb = "are"
	}
	return fmt.Sprintf("%s, which this job waited on, %s done now: closed, with any pull request merged into the base branch. "+
		"Fetch the base branch again and go ahead with the work. If what you need is still missing, ask again.", tickets.HashNumbers(numbers), verb)
}
