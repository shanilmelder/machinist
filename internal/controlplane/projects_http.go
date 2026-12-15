package controlplane

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/tickets"
)

const (
	maxProjectNameRunes        = 80
	maxProjectDescriptionRunes = 2000
)

// projectView is a project as the web app and API show it.
type projectView struct {
	tickets.Project
	// ActiveJobs counts the project's jobs that have not ended.
	ActiveJobs int `json:"active_jobs"`
}

type projectRequest struct {
	Name        string `json:"name"`
	Repo        string `json:"repo"`
	Description string `json:"description"`
	// Image is the container image the project's jobs run in. Left out of a
	// PATCH, the project keeps its image; "" clears it.
	Image *string `json:"image"`
}

// image is the image the request asks for, trimmed, or fallback when it
// leaves the image out.
func (request projectRequest) image(fallback string) string {
	if request.Image == nil {
		return fallback
	}
	return strings.TrimSpace(*request.Image)
}

func (request projectRequest) validate() error {
	name := strings.TrimSpace(request.Name)
	switch {
	case name == "":
		return errors.New("name is required")
	case utf8.RuneCountInString(name) > maxProjectNameRunes:
		return fmt.Errorf("name is longer than %d characters", maxProjectNameRunes)
	case utf8.RuneCountInString(strings.TrimSpace(request.Description)) > maxProjectDescriptionRunes:
		return fmt.Errorf("description is longer than %d characters", maxProjectDescriptionRunes)
	}
	if image := request.image(""); image != "" {
		if err := config.ValidImage(image); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request, _ string) {
	projects, err := s.store.Projects(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	active, err := s.store.ActiveTicketsByProject(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	views := make([]projectView, len(projects))
	for index, project := range projects {
		views[index] = projectView{Project: project, ActiveJobs: active[project.ID]}
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": views})
}

func (s *Server) getProject(w http.ResponseWriter, r *http.Request, _ string) {
	project, ok := s.findProject(w, r)
	if !ok {
		return
	}
	s.writeProject(w, r, http.StatusOK, project)
}

// createProject makes a project for a connected repository that has none.
func (s *Server) createProject(w http.ResponseWriter, r *http.Request, tokenName string) {
	var request projectRequest
	if !decodeJSON(w, r, 8<<10, &request) {
		return
	}
	if err := request.validate(); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	repo := strings.TrimSpace(request.Repo)
	if repo == "" {
		writeError(w, http.StatusBadRequest, errors.New("repo is required"))
		return
	}
	repository, err := s.resolveConnectedRepo(r, repo)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	project, err := s.store.CreateProject(r.Context(), tickets.NewProject{
		Name:        request.Name,
		Repo:        repository,
		Description: request.Description,
		Image:       request.image(""),
		CreatedBy:   actorName,
	})
	if errors.Is(err, tickets.ErrProjectExists) {
		existing, findErr := s.store.ProjectForRepo(r.Context(), repository)
		if findErr != nil {
			writeError(w, http.StatusConflict, fmt.Errorf("%s already has a project", repository))
			return
		}
		writeError(w, http.StatusConflict, fmt.Errorf("%s already belongs to project %q", repository, existing.Name))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r, "project.created", actorID, actorName, project.ID, "succeeded", slog.String("repo", project.Repo))
	s.writeProject(w, r, http.StatusCreated, project)
}

// updateProject renames a project or changes its description or image. Its
// repository never changes: jobs and automations find their project by
// repository.
func (s *Server) updateProject(w http.ResponseWriter, r *http.Request, tokenName string) {
	current, ok := s.findProject(w, r)
	if !ok {
		return
	}
	var request projectRequest
	if !decodeJSON(w, r, 8<<10, &request) {
		return
	}
	if repo := strings.TrimSpace(request.Repo); repo != "" && !strings.EqualFold(repo, current.Repo) {
		writeError(w, http.StatusBadRequest, errors.New("a project's repository cannot change; make a new project instead"))
		return
	}
	if err := request.validate(); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	project, err := s.store.UpdateProject(r.Context(), current.ID, request.Name, request.Description, request.image(current.Image))
	if errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusNotFound, fmt.Errorf("project %q does not exist", current.ID))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "project.updated", actorID, actorName, project.ID, "succeeded", slog.String("image", project.Image))
	s.writeProject(w, r, http.StatusOK, project)
}

// deleteProject removes a project once nothing would start jobs in it: no
// active jobs and no automation on its repository. Ended jobs keep its ID.
func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request, tokenName string) {
	project, ok := s.findProject(w, r)
	if !ok {
		return
	}
	active, err := s.store.ActiveTicketsInProject(r.Context(), project.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if active > 0 {
		writeError(w, http.StatusConflict, fmt.Errorf("project %q has %d active %s; cancel or finish them first", project.Name, active, plural(active, "job", "jobs")))
		return
	}
	automations, err := s.schedule.Status(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	var using []string
	for _, automation := range automations {
		if strings.EqualFold(automation.Repo, project.Repo) {
			using = append(using, automation.Name)
		}
	}
	if len(using) > 0 {
		writeError(w, http.StatusConflict, fmt.Errorf("project %q is used by %s %s; delete or move them first", project.Name, plural(len(using), "automation", "automations"), strings.Join(using, ", ")))
		return
	}
	if err := s.store.DeleteProject(r.Context(), project.ID); err != nil && !errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "project.deleted", actorID, actorName, project.ID, "succeeded")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) findProject(w http.ResponseWriter, r *http.Request) (tickets.Project, bool) {
	id := r.PathValue("id")
	project, err := s.store.Project(r.Context(), id)
	if errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusNotFound, fmt.Errorf("project %q does not exist", id))
		return tickets.Project{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return tickets.Project{}, false
	}
	return project, true
}

func (s *Server) writeProject(w http.ResponseWriter, r *http.Request, status int, project tickets.Project) {
	active, err := s.store.ActiveTicketsInProject(r.Context(), project.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, status, projectView{Project: project, ActiveJobs: active})
}

func plural(count int, one, many string) string {
	if count == 1 {
		return one
	}
	return many
}
