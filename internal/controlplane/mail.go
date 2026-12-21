package controlplane

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/config"
)

// mailTimeout bounds sending one message, from dialing to the last reply.
const mailTimeout = 20 * time.Second

// mailer sends plain-text mail.
type mailer interface {
	Send(ctx context.Context, to, subject, body string) error
}

// smtpMailer sends through the mail server in config.yaml's email section.
type smtpMailer struct {
	settings config.Email
	// dial connects to the server; tests replace it.
	dial func(ctx context.Context, address string) (net.Conn, error)
	// tlsConfig checks the server's certificate; tests replace it.
	tlsConfig *tls.Config
}

func newMailer(settings config.Email) mailer {
	if !settings.Enabled() {
		return nil
	}
	return &smtpMailer{settings: settings, tlsConfig: &tls.Config{ServerName: settings.SMTPHost, MinVersion: tls.VersionTLS12}}
}

// Send delivers one message. Port 465 speaks TLS from the start; any other
// port must offer STARTTLS, or nothing is sent: an invite link must not cross
// the network in the clear.
func (m *smtpMailer) Send(ctx context.Context, to, subject, body string) error {
	recipient, err := mail.ParseAddress(to)
	if err != nil {
		return fmt.Errorf("%q is not an email address", to)
	}
	ctx, cancel := context.WithTimeout(ctx, mailTimeout)
	defer cancel()
	address := net.JoinHostPort(m.settings.SMTPHost, strconv.Itoa(m.settings.SMTPPort))
	dial := m.dial
	if dial == nil {
		dial = func(ctx context.Context, address string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", address)
		}
	}
	conn, err := dial(ctx, address)
	if err != nil {
		return fmt.Errorf("reach the mail server %s: %w", address, err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	implicitTLS := m.settings.SMTPPort == 465
	if implicitTLS {
		conn = tls.Client(conn, m.tlsConfig)
	}
	client, err := smtp.NewClient(conn, m.settings.SMTPHost)
	if err != nil {
		conn.Close()
		return fmt.Errorf("talk to the mail server: %w", err)
	}
	defer client.Close()
	if !implicitTLS {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("the mail server does not offer STARTTLS; use a server that does, or port 465")
		}
		if err := client.StartTLS(m.tlsConfig); err != nil {
			return fmt.Errorf("start TLS with the mail server: %w", err)
		}
	}
	if m.settings.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", m.settings.Username, m.settings.Password, m.settings.SMTPHost)); err != nil {
			return fmt.Errorf("sign in to the mail server as %s: %w", m.settings.Username, err)
		}
	}
	if err := client.Mail(m.settings.Sender()); err != nil {
		return fmt.Errorf("the mail server refused the sender %s: %w", m.settings.Sender(), err)
	}
	if err := client.Rcpt(recipient.Address); err != nil {
		return fmt.Errorf("the mail server refused %s: %w", recipient.Address, err)
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := writer.Write(message(m.settings.From, recipient.Address, subject, body)); err != nil {
		writer.Close()
		return err
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("the mail server did not accept the message: %w", err)
	}
	return client.Quit()
}

// message is a plain-text email, its lines ended with CRLF.
func message(from, to, subject, body string) []byte {
	id := make([]byte, 12)
	_, _ = rand.Read(id)
	domain := "machinist"
	if address, err := mail.ParseAddress(from); err == nil {
		domain = address.Address[strings.LastIndex(address.Address, "@")+1:]
	}
	headers := []string{
		"From: " + oneLine(from),
		"To: " + oneLine(to),
		"Subject: " + mime.QEncoding.Encode("utf-8", oneLine(subject)),
		"Date: " + time.Now().UTC().Format(time.RFC1123Z),
		"Message-ID: <" + hex.EncodeToString(id) + "@" + domain + ">",
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=utf-8",
		"Content-Transfer-Encoding: 8bit",
		"Auto-Submitted: auto-generated",
	}
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	for i, line := range lines {
		// A line of a single dot would end the message early.
		if strings.HasPrefix(line, ".") {
			lines[i] = "." + line
		}
	}
	return []byte(strings.Join(headers, "\r\n") + "\r\n\r\n" + strings.Join(lines, "\r\n") + "\r\n")
}

// oneLine keeps a header value to one line, so no value can add a header.
func oneLine(value string) string {
	return strings.Join(strings.Fields(strings.NewReplacer("\r", " ", "\n", " ").Replace(value)), " ")
}

// inviteEmail is the message that carries an invite link. role is empty
// when the person's sign-in gives it; how says how they may sign in.
func inviteEmail(instance, role, how, link string, expires time.Time) (subject, body string) {
	subject = "You're invited to Machinist"
	if instance != "" {
		subject += " at " + instance
	}
	as := ""
	if role != "" {
		as = " as " + role
	}
	body = fmt.Sprintf(`You have been invited to Machinist%s.

Open this link to accept, and %s:

%s

The link works once, until %s. If you were not expecting this invite, you can ignore it.
`, as, how, link, expires.UTC().Format("2 January 2006 15:04 MST"))
	return subject, body
}

// signInChoices says how an invited person may sign in, for an invite email.
func (s *Server) signInChoices() string {
	auth := s.state().config.Auth
	var ways []string
	if auth.Password.Enabled {
		ways = append(ways, "choose a password")
	}
	if auth.GitHub.Enabled {
		ways = append(ways, "GitHub")
	}
	if auth.Microsoft.Enabled {
		ways = append(ways, "Microsoft")
	}
	if auth.Auth0.Enabled {
		ways = append(ways, "your organization's sign-in")
	}
	accounts := ways
	if auth.Password.Enabled {
		accounts = ways[1:]
	}
	switch {
	case len(ways) == 0:
		return "sign in"
	case len(accounts) == 0:
		return ways[0]
	}
	list := accounts[0]
	if len(accounts) > 1 {
		list = strings.Join(accounts[:len(accounts)-1], ", ") + " or " + accounts[len(accounts)-1]
	}
	if auth.Password.Enabled {
		return "choose a password, or sign in with " + list
	}
	return "sign in with " + list
}
