package controlplane

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/owainlewis/machinist/internal/tickets"
)

// pauseJob pauses a working job: a running one stops before its next step,
// and a queued one at once.
func (s *Server) pauseJob(ctx context.Context, id, by string) (tickets.Ticket, error) {
	ticket, err := s.store.Pause(ctx, id, by)
	if err != nil {
		return tickets.Ticket{}, err
	}
	if s.engine != nil && ticket.State == tickets.StatePaused {
		s.engine.UnpinThrough(ticket.ID, ticket.UpdatedAt)
	}
	return ticket, nil
}

// resumeJob sends a paused job back to work from the step it stopped before.
func (s *Server) resumeJob(ctx context.Context, id, by string) (tickets.Ticket, error) {
	ticket, err := s.store.Resume(ctx, id, by)
	if err != nil {
		return tickets.Ticket{}, err
	}
	if s.engine != nil {
		s.engine.UnpinBefore(ticket.ID, ticket.UpdatedAt)
	}
	return ticket, nil
}

func (s *Server) pauseTicket(w http.ResponseWriter, r *http.Request, tokenName string) {
	ticket, err := s.pauseJob(r.Context(), r.PathValue("id"), tokenName)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "job.paused", actorID, actorName, ticket.ID, "succeeded")
	s.writeTicket(w, r, http.StatusOK, ticket)
}

func (s *Server) resumeTicket(w http.ResponseWriter, r *http.Request, tokenName string) {
	ticket, err := s.resumeJob(r.Context(), r.PathValue("id"), tokenName)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "job.resumed", actorID, actorName, ticket.ID, "succeeded")
	s.writeTicket(w, r, http.StatusOK, ticket)
}

func (s *Server) pauseRunJob(w http.ResponseWriter, r *http.Request, tokenName string) {
	ticket, err := s.pauseJob(r.Context(), r.PathValue("id"), tokenName)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "job.paused", actorID, actorName, ticket.ID, "succeeded")
	s.writeJob(w, r, http.StatusOK, ticket)
}

func (s *Server) resumeRunJob(w http.ResponseWriter, r *http.Request, tokenName string) {
	ticket, err := s.resumeJob(r.Context(), r.PathValue("id"), tokenName)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "job.resumed", actorID, actorName, ticket.ID, "succeeded")
	s.writeJob(w, r, http.StatusOK, ticket)
}

func (s *Server) mcpPauseJob(r *http.Request, auth tickets.TokenAuth, raw []byte) (any, error) {
	id, err := mcpJobID(raw)
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	ticket, err := s.pauseJob(ctx, id, auth.Name)
	switch {
	case errors.Is(err, tickets.ErrNotFound):
		return nil, fmt.Errorf("job %q not found", id)
	case errors.Is(err, tickets.ErrNotWorking):
		return nil, fmt.Errorf("job %q is not queued or running", id)
	case errors.Is(err, tickets.ErrTicketEnded):
		return nil, fmt.Errorf("job %q is being cancelled", id)
	case err != nil:
		return nil, err
	}
	s.audit(r, "job.paused", auth.ID, auth.Name, ticket.ID, "succeeded")
	return s.mcpJobDetail(ctx, ticket)
}

func (s *Server) mcpResumeJob(r *http.Request, auth tickets.TokenAuth, raw []byte) (any, error) {
	id, err := mcpJobID(raw)
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	ticket, err := s.resumeJob(ctx, id, auth.Name)
	switch {
	case errors.Is(err, tickets.ErrNotFound):
		return nil, fmt.Errorf("job %q not found", id)
	case errors.Is(err, tickets.ErrNotPaused):
		return nil, fmt.Errorf("job %q is not paused", id)
	case err != nil:
		return nil, err
	}
	s.audit(r, "job.resumed", auth.ID, auth.Name, ticket.ID, "succeeded")
	return s.mcpJobDetail(ctx, ticket)
}

// mcpJobID reads the id argument a job tool takes.
func mcpJobID(raw []byte) (string, error) {
	var args struct {
		ID string `json:"id"`
	}
	if err := decodeMCPArgs(raw, &args); err != nil {
		return "", err
	}
	id := strings.TrimSpace(args.ID)
	if id == "" {
		return "", errors.New("id is required")
	}
	return id, nil
}
