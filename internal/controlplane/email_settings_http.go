package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"strings"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/tickets"
)

// savedEmail is the mail server an admin set up in the web app, as the
// database keeps it: the password sealed.
type savedEmail struct {
	SMTPHost string `json:"smtp_host"`
	SMTPPort int    `json:"smtp_port"`
	From     string `json:"from"`
	Username string `json:"username,omitempty"`
	// Password is sealed with MACHINIST_SECRET_KEY.
	Password string `json:"password,omitempty"`
}

// emailSettingsView is the mail server as Settings shows it: never its
// password, only whether it has one.
type emailSettingsView struct {
	Configured bool `json:"configured"`
	// Source is where the settings come from: config for config.yaml, which
	// the web app cannot change, settings for the web app, or empty.
	Source      string `json:"source"`
	SMTPHost    string `json:"smtp_host,omitempty"`
	SMTPPort    int    `json:"smtp_port,omitempty"`
	From        string `json:"from,omitempty"`
	Username    string `json:"username,omitempty"`
	HasPassword bool   `json:"has_password"`
	// CanSave says whether the web app can keep a password, which needs
	// MACHINIST_SECRET_KEY.
	CanSavePassword bool `json:"can_save_password"`
}

const emailPasswordPlace = "settings/email"

// savedEmailSettings reads the mail server saved in the web app, if any, with
// its password opened.
func (s *Server) savedEmailSettings(ctx context.Context) (config.Email, bool, error) {
	raw, err := s.store.Setting(ctx, tickets.SettingEmail)
	if errors.Is(err, tickets.ErrNotFound) {
		return config.Email{}, false, nil
	}
	if err != nil {
		return config.Email{}, false, err
	}
	var saved savedEmail
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		return config.Email{}, false, fmt.Errorf("read the saved mail settings: %w", err)
	}
	email := config.Email{SMTPHost: saved.SMTPHost, SMTPPort: saved.SMTPPort, From: saved.From, Username: saved.Username}
	if saved.Password != "" {
		if s.secrets == nil {
			return email, true, fmt.Errorf("the saved mail server's password is sealed, and %s is not set", config.SecretKeyEnv)
		}
		email.Password, err = s.secrets.Open(saved.Password, emailPasswordPlace)
		if err != nil {
			return email, true, fmt.Errorf("open the saved mail server's password: %w; save the email settings again", err)
		}
	}
	return email, true, nil
}

// currentMailer is the mailer to send with: config.yaml's, else the one saved
// in the web app, else nil.
func (s *Server) currentMailer(ctx context.Context) (mailer, error) {
	if s.mailer != nil {
		return s.mailer, nil
	}
	email, ok, err := s.savedEmailSettings(ctx)
	if err != nil || !ok {
		return nil, err
	}
	if s.newMailer != nil {
		return s.newMailer(email), nil
	}
	return newMailer(email), nil
}

func (s *Server) emailSettings(w http.ResponseWriter, r *http.Request, _ string) {
	view := emailSettingsView{CanSavePassword: s.secrets != nil}
	if configured := s.state().config.Email; configured.Enabled() {
		view = emailSettingsView{Configured: true, Source: "config", SMTPHost: configured.SMTPHost, SMTPPort: configured.SMTPPort, From: configured.From, Username: configured.Username, HasPassword: configured.Password != ""}
	} else if raw, err := s.store.Setting(r.Context(), tickets.SettingEmail); err == nil {
		var saved savedEmail
		if err := json.Unmarshal([]byte(raw), &saved); err == nil {
			view.Configured, view.Source = true, "settings"
			view.SMTPHost, view.SMTPPort, view.From, view.Username, view.HasPassword = saved.SMTPHost, saved.SMTPPort, saved.From, saved.Username, saved.Password != ""
		}
	} else if !errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, view)
}

// saveEmailSettings saves the mail server to send invites through. A blank
// password keeps the one saved, when the server and user name are unchanged.
func (s *Server) saveEmailSettings(w http.ResponseWriter, r *http.Request, tokenName string) {
	if s.state().config.Email.Enabled() {
		writeError(w, http.StatusConflict, errors.New("email is set up in config.yaml; change it there"))
		return
	}
	var req struct {
		SMTPHost string `json:"smtp_host"`
		SMTPPort int    `json:"smtp_port"`
		From     string `json:"from"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	email, err := config.Email{SMTPHost: req.SMTPHost, SMTPPort: req.SMTPPort, From: req.From, Username: req.Username}.Checked()
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	saved := savedEmail{SMTPHost: email.SMTPHost, SMTPPort: email.SMTPPort, From: email.From, Username: email.Username}
	if email.Username != "" {
		password := req.Password
		if password == "" {
			previous, ok, err := s.savedEmailSettings(r.Context())
			if err == nil && ok && previous.Username == email.Username && strings.EqualFold(previous.SMTPHost, email.SMTPHost) {
				password = previous.Password
			}
		}
		if password == "" {
			writeError(w, http.StatusBadRequest, errors.New("password: give the password for "+email.Username))
			return
		}
		if s.secrets == nil {
			writeError(w, http.StatusConflict, fmt.Errorf("machinist keeps a mail password only sealed: set %s on the control plane, or put the email settings in config.yaml", config.SecretKeyEnv))
			return
		}
		if saved.Password, err = s.secrets.Seal(password, emailPasswordPlace); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	raw, err := json.Marshal(saved)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.store.SetSetting(r.Context(), tickets.SettingEmail, string(raw)); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "settings.email_saved", actorID, actorName, email.SMTPHost, "succeeded")
	s.emailSettings(w, r, tokenName)
}

func (s *Server) deleteEmailSettings(w http.ResponseWriter, r *http.Request, tokenName string) {
	if err := s.store.DeleteSetting(r.Context(), tickets.SettingEmail); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "settings.email_removed", actorID, actorName, "", "succeeded")
	w.WriteHeader(http.StatusNoContent)
}

// testEmail sends a message through the mail server, to check it works.
func (s *Server) testEmail(w http.ResponseWriter, r *http.Request, tokenName string) {
	var req struct {
		To string `json:"to"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	to, err := mail.ParseAddress(strings.TrimSpace(req.To))
	if err != nil {
		writeError(w, http.StatusBadRequest, errors.New("to: give an email address to send the test to"))
		return
	}
	sender, err := s.currentMailer(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if sender == nil {
		writeError(w, http.StatusConflict, errors.New("email is not set up"))
		return
	}
	if err := sender.Send(r.Context(), to.Address, "Machinist test email", "Machinist can send email: invite links will go out by email.\n"); err != nil {
		writeError(w, http.StatusBadGateway, fmt.Errorf("the test email was not sent: %w", err))
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "settings.email_tested", actorID, actorName, to.Address, "succeeded", slog.String("to", to.Address))
	writeJSON(w, http.StatusOK, map[string]any{"sent": true})
}
