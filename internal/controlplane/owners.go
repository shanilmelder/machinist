package controlplane

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/tickets"
)

// requestOwner is the person a request acts for, whose runner runs the jobs
// it starts: the signed-in user, or the user a token belongs to. It is empty
// for a token that belongs to no one, such as one made with the CLI.
func (s *Server) requestOwner(r *http.Request) string {
	p, ok := principalFromRequest(r)
	if !ok {
		return ""
	}
	if p.Kind == "user" {
		return p.UserID
	}
	if p.TokenID == "" {
		return ""
	}
	owner, err := s.store.TokenOwner(r.Context(), p.TokenID)
	if err != nil {
		return ""
	}
	return owner
}

// userLogins maps each user ID to its GitHub login.
func (s *Server) userLogins(ctx context.Context) (map[string]string, error) {
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	logins := make(map[string]string, len(users))
	for _, user := range users {
		logins[user.ID] = user.GitHubLogin
	}
	return logins, nil
}

// signedInUser is the person behind a request made with a GitHub sign-in.
// Personal runners belong to people, so a token cannot make one.
func signedInUser(w http.ResponseWriter, r *http.Request) (Principal, bool) {
	p, ok := principalFromRequest(r)
	if !ok || p.Kind != "user" || p.UserID == "" {
		writeError(w, http.StatusForbidden, errors.New("sign in with GitHub to manage your own runners"))
		return Principal{}, false
	}
	return p, true
}

// MyRunner is one of the signed-in person's runners.
type MyRunner struct {
	tickets.PersonalRunner
	// Online is true when the runner asked for work recently and has not
	// said it stopped since.
	Online      bool       `json:"online"`
	LastContact *time.Time `json:"last_contact,omitempty"`
	StoppedAt   *time.Time `json:"stopped_at,omitempty"`
}

// myRunners lists the signed-in person's runners, with whether each is online.
func (s *Server) myRunners(ctx context.Context, userID string) ([]MyRunner, error) {
	owned, err := s.store.UserRunners(ctx, userID)
	if err != nil {
		return nil, err
	}
	fleet, _, err := s.store.Fleet(ctx)
	if err != nil {
		return nil, err
	}
	known := make(map[string]tickets.Runner, len(fleet))
	for _, runner := range fleet {
		known[runner.Name] = runner
	}
	views := make([]MyRunner, 0, len(owned))
	for _, runner := range owned {
		view := MyRunner{PersonalRunner: runner}
		if found, ok := known[runner.Name]; ok && !found.LastContact.IsZero() {
			at := found.LastContact
			view.LastContact = &at
			view.StoppedAt = found.StoppedAt
			view.Online = s.runnerOnline(found)
		}
		views = append(views, view)
	}
	return views, nil
}

func (s *Server) listMyRunners(w http.ResponseWriter, r *http.Request, _ string) {
	p, ok := signedInUser(w, r)
	if !ok {
		return
	}
	runners, err := s.myRunners(r.Context(), p.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runners": runners})
}

// runnerNamePattern keeps runner names safe in URLs, logs and file names.
var runnerNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// CreatedRunner is returned once, when a person makes a runner: the token
// appears nowhere else.
type CreatedRunner struct {
	Token string `json:"token"`
	Name  string `json:"name"`
	// ControlPlane is the address the runner dials, for its runner.yaml.
	ControlPlane string `json:"control_plane"`
	// RunnerImage is the image to run the runner in Docker, from
	// server.runner_image; empty when it is not set.
	RunnerImage string     `json:"runner_image,omitempty"`
	Runners     []MyRunner `json:"runners"`
}

func (s *Server) createMyRunner(w http.ResponseWriter, r *http.Request, tokenName string) {
	p, ok := signedInUser(w, r)
	if !ok {
		return
	}
	var request struct {
		Name      string `json:"name"`
		Shareable bool   `json:"shareable"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &request) {
		return
	}
	name := strings.TrimSpace(request.Name)
	if !runnerNamePattern.MatchString(name) {
		writeError(w, http.StatusBadRequest, errors.New("name a runner with up to 63 letters, digits, dots, dashes or underscores, starting with a letter or digit"))
		return
	}
	token, err := s.store.CreateOwnedToken(r.Context(), tickets.NewToken{Name: name, Role: tickets.RoleRunner, OwnerUserID: p.UserID, Shareable: request.Shareable})
	if errors.Is(err, tickets.ErrTokenExists) {
		writeError(w, http.StatusConflict, fmt.Errorf("a runner or token named %q already exists; choose another name", name))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	fmt.Fprintf(s.log, "machinist: %s made runner %q (shareable: %t)\n", tokenName, name, request.Shareable)
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "runner.created", actorID, actorName, name, "succeeded")
	runners, err := s.myRunners(r.Context(), p.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, CreatedRunner{
		Token:        token,
		Name:         name,
		ControlPlane: s.controlPlaneURL(r),
		RunnerImage:  runnerImage(s.state().config.Server.RunnerImage, s.version),
		Runners:      runners,
	})
}

// releaseVersion is a published version, such as 0.1.18 or v1.2.3, which the
// runner image is tagged with. A development build has no such tag.
var releaseVersion = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+$`)

// runnerImage is image tagged with the control plane's version, so a new
// runner matches it, unless image names its own tag or digest.
func runnerImage(image, version string) string {
	if image == "" || strings.Contains(image, "@") {
		return image
	}
	if strings.Contains(image[strings.LastIndex(image, "/")+1:], ":") {
		return image
	}
	if releaseVersion.MatchString(version) {
		return image + ":" + version
	}
	return image
}

// controlPlaneURL is the address a runner should dial: the public URL when
// one is set, otherwise the address this request came to.
func (s *Server) controlPlaneURL(r *http.Request) string {
	if public := strings.TrimRight(s.state().config.Server.PublicURL, "/"); public != "" {
		return public
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (s *Server) updateMyRunner(w http.ResponseWriter, r *http.Request, tokenName string) {
	p, ok := signedInUser(w, r)
	if !ok {
		return
	}
	var request struct {
		Shareable *bool `json:"shareable"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &request) {
		return
	}
	if request.Shareable == nil {
		writeError(w, http.StatusBadRequest, errors.New("send shareable: true or false"))
		return
	}
	name := r.PathValue("name")
	if !s.myRunnerError(w, s.store.SetRunnerShareable(r.Context(), name, p.UserID, *request.Shareable), name) {
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "runner.shareable_changed", actorID, actorName, name, "succeeded")
	s.listMyRunners(w, r, tokenName)
}

func (s *Server) removeMyRunner(w http.ResponseWriter, r *http.Request, tokenName string) {
	p, ok := signedInUser(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if !s.myRunnerError(w, s.store.RevokeUserRunner(r.Context(), name, p.UserID), name) {
		return
	}
	fmt.Fprintf(s.log, "machinist: %s removed runner %q\n", tokenName, name)
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "runner.removed", actorID, actorName, name, "succeeded")
	s.listMyRunners(w, r, tokenName)
}

// myRunnerError writes the response for a failed change to a person's runner
// and reports whether there was none.
func (s *Server) myRunnerError(w http.ResponseWriter, err error, name string) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, tickets.ErrNotFound), errors.Is(err, tickets.ErrNotYourRunner):
		// Someone else's runner looks like no runner at all.
		writeError(w, http.StatusNotFound, fmt.Errorf("you have no runner named %q", name))
	default:
		writeError(w, http.StatusInternalServerError, err)
	}
	return false
}
