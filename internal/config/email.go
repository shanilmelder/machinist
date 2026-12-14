package config

import (
	"errors"
	"fmt"
	"net/mail"
	"strings"
)

// SMTPPasswordEnv holds the password for email.username.
const SMTPPasswordEnv = "MACHINIST_SMTP_PASSWORD"

// Email configures sending mail, which Machinist uses to send invite links.
// Without it, an admin copies each invite link and sends it themselves.
type Email struct {
	// SMTPHost and SMTPPort are the mail server to send through. Port 465
	// speaks TLS from the start; any other port, 587 by default, upgrades with
	// STARTTLS, which Machinist requires.
	SMTPHost string `yaml:"smtp_host"`
	SMTPPort int    `yaml:"smtp_port"`
	// From is the sender, such as "Machinist <machinist@example.com>".
	From string `yaml:"from"`
	// Username signs in to the mail server, with the password in
	// MACHINIST_SMTP_PASSWORD. Empty sends without signing in.
	Username string `yaml:"username"`
	Password string `yaml:"-"`
}

// Enabled reports whether Machinist sends mail.
func (e Email) Enabled() bool { return e.SMTPHost != "" }

// Sender is the From address alone, such as machinist@example.com.
func (e Email) Sender() string {
	address, err := mail.ParseAddress(e.From)
	if err != nil {
		return e.From
	}
	return address.Address
}

func applyEmailDefaults(email Email, getenv func(string) string) (Email, error) {
	if strings.TrimSpace(email.SMTPHost) == "" {
		if strings.TrimSpace(email.From) != "" || strings.TrimSpace(email.Username) != "" || email.SMTPPort != 0 {
			return Email{}, errors.New("email: set smtp_host to the mail server to send through")
		}
		return Email{}, nil
	}
	email, err := email.Checked()
	if err != nil {
		return Email{}, fmt.Errorf("email.%w", err)
	}
	if email.Username != "" {
		email.Password = getenv(SMTPPasswordEnv)
		if email.Password == "" {
			return Email{}, fmt.Errorf("email.username is set: put its password in %s", SMTPPasswordEnv)
		}
	}
	return email, nil
}

// Checked trims e's settings, fills in the default port, and says which is
// wrong, if any, naming it as config.yaml does. Its password is not checked.
func (e Email) Checked() (Email, error) {
	e.SMTPHost = strings.TrimSpace(e.SMTPHost)
	e.From = strings.TrimSpace(e.From)
	e.Username = strings.TrimSpace(e.Username)
	if e.SMTPHost == "" {
		return Email{}, errors.New("smtp_host: set the mail server to send through")
	}
	if strings.ContainsAny(e.SMTPHost, ":/ ") {
		return Email{}, fmt.Errorf("smtp_host: %q should be a host name alone; give the port in smtp_port", e.SMTPHost)
	}
	if e.SMTPPort == 0 {
		e.SMTPPort = 587
	}
	if e.SMTPPort < 1 || e.SMTPPort > 65535 {
		return Email{}, fmt.Errorf("smtp_port: %d is not a port", e.SMTPPort)
	}
	if e.From == "" {
		return Email{}, errors.New("from: set the sender, such as \"Machinist <machinist@example.com>\"")
	}
	if _, err := mail.ParseAddress(e.From); err != nil {
		return Email{}, fmt.Errorf("from: %q is not an email address", e.From)
	}
	return e, nil
}
