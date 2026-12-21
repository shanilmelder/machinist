package tickets

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Accounts a person links to their Machinist account, besides GitHub, whose
// identity is the users row's own.
const (
	// ProviderMicrosoft is a Microsoft account, work or personal, that the
	// person signs in with.
	ProviderMicrosoft = "microsoft"
	// ProviderAzureDevOps is the person's Azure DevOps identity, proven by a
	// personal access token they gave, which Machinist keeps sealed.
	ProviderAzureDevOps = "azure_devops"
	// ProviderGitHub is a personal access token for the member's GitHub
	// account, which Machinist keeps sealed and their jobs use. The account
	// itself is the users row's.
	ProviderGitHub = "github"
	// ProviderAuth0 is an Auth0 user the person signs in as. Its subject is
	// Auth0's user ID, such as auth0|65f… or google-oauth2|10….
	ProviderAuth0 = "auth0"
)

var (
	// ErrAccountTaken means the account is linked to another member already.
	ErrAccountTaken = errors.New("that account is linked to another member of this Machinist")
	// ErrAlreadyLinked means the member has another account of that kind linked.
	ErrAlreadyLinked = errors.New("another account of that kind is linked; unlink it first")
	// ErrLastSignIn means unlinking would leave the member no way to sign in.
	ErrLastSignIn = errors.New("this is your only way to sign in; link another account before unlinking it")
	// ErrOtherGitHubAccount means a GitHub token is for an account other than
	// the one the member linked.
	ErrOtherGitHubAccount = errors.New("that token is for another GitHub account than the one linked to yours; unlink GitHub first to change accounts")
)

// LinkedAccount is an account a member linked to theirs.
type LinkedAccount struct {
	UserID   string `json:"-"`
	Provider string `json:"provider"`
	// Subject is the account's lasting ID at its provider: tenant:object for
	// Microsoft, the identity ID for Azure DevOps.
	Subject string `json:"-"`
	Name    string `json:"name"`
	// Email is the account's sign-in name, lower case.
	Email string `json:"email"`
	// Secret is a sealed token, for Azure DevOps; see the secretbox package.
	Secret string `json:"-"`
	// Organization is the Azure DevOps organization the account and its
	// token are for: a member links one for each. It is empty for others.
	Organization string    `json:"organization,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// MicrosoftProfile is who a Microsoft sign-in proved someone to be.
type MicrosoftProfile struct {
	TenantID string
	ObjectID string
	Name     string
	// Email is their sign-in name, as Microsoft gave it.
	Email string
}

// Subject is the account's lasting ID: its object ID within its tenant.
func (p MicrosoftProfile) Subject() string {
	return strings.ToLower(p.TenantID) + ":" + strings.ToLower(p.ObjectID)
}

// ResolveMicrosoftLogin is ResolveGitHubLogin for a Microsoft sign-in: the
// member who linked the account, else one made by the invite whose link the
// person followed. Only an email invite takes a Microsoft account, and only
// through its link: Microsoft does not say whether an email is verified, so it
// matches no invite by itself.
func (s *Store) ResolveMicrosoftLogin(ctx context.Context, profile MicrosoftProfile, inviteID string) (GitHubLoginResult, error) {
	if strings.TrimSpace(profile.TenantID) == "" || strings.TrimSpace(profile.ObjectID) == "" {
		return GitHubLoginResult{}, errors.New("microsoft profile requires a tenant and object ID")
	}
	subject := profile.Subject()
	name := truncateField(strings.TrimSpace(profile.Name), 256)
	email := truncateField(strings.ToLower(strings.TrimSpace(profile.Email)), 320)
	now := s.now().UTC()
	nowStamp := stamp(now)
	var result GitHubLoginResult
	var retErr error
	err := s.inTx(ctx, func(tx querier) error {
		if _, err := tx.ExecContext(ctx, `UPDATE auth_state SET id = id WHERE id = 1`); err != nil {
			return err
		}
		var userID string
		err := tx.QueryRowContext(ctx, `SELECT user_id FROM linked_accounts WHERE provider = ? AND subject = ?`, ProviderMicrosoft, subject).Scan(&userID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			user, err := userInTx(ctx, tx, userID)
			if err != nil {
				return err
			}
			if user.DisabledAt != nil {
				result, retErr = GitHubLoginResult{User: user, Outcome: "denied_disabled"}, ErrUserDisabled
				return nil
			}
			if _, err := tx.ExecContext(ctx, `UPDATE linked_accounts SET name = ?, email = ?, updated_at = ? WHERE provider = ? AND subject = ?`, name, email, nowStamp, ProviderMicrosoft, subject); err != nil {
				return err
			}
			// A member who signs in with GitHub too keeps GitHub's profile.
			if user.GitHubID == "" {
				if _, err := tx.ExecContext(ctx, `UPDATE users SET name = ?, email = ?, updated_at = ? WHERE id = ?`, name, email, nowStamp, user.ID); err != nil {
					return err
				}
				user.Name, user.Email = name, email
			}
			result = GitHubLoginResult{User: user, Outcome: "existing"}
			return nil
		}

		var invite Invite
		if inviteID != "" {
			err = tx.QueryRowContext(ctx, `
				SELECT id, role, github_login, email, created_by FROM invites
				WHERE id = ? AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > ?`,
				inviteID, nowStamp,
			).Scan(&invite.ID, &invite.Role, &invite.GitHubLogin, &invite.Email, &invite.CreatedBy)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if invite.ID == "" || invite.Email == "" {
			result, retErr = GitHubLoginResult{Outcome: "denied_not_invited"}, ErrNotInvited
			return nil
		}
		idHex, err := randomHex(16)
		if err != nil {
			return err
		}
		user := User{ID: "usr_" + idHex, Role: invite.Role, Email: email, Name: name, InvitedBy: invite.CreatedBy, CreatedAt: now, UpdatedAt: now}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO users(id, role, github_id, github_login, email, name, avatar_url, invited_by, created_at, updated_at)
			VALUES(?, ?, NULL, '', ?, ?, '', ?, ?, ?)`,
			user.ID, user.Role, user.Email, user.Name, user.InvitedBy, nowStamp, nowStamp,
		); err != nil {
			return err
		}
		if err := insertLinkedAccount(ctx, tx, LinkedAccount{UserID: user.ID, Provider: ProviderMicrosoft, Subject: subject, Name: name, Email: email}, nowStamp); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE invites SET accepted_by = ?, accepted_at = ? WHERE id = ?`, user.ID, nowStamp, invite.ID); err != nil {
			return err
		}
		result = GitHubLoginResult{User: user, Outcome: "invited", InviteID: invite.ID}
		return nil
	})
	if err != nil {
		return GitHubLoginResult{}, err
	}
	return result, retErr
}

// LinkGitHub links a GitHub account to a member who has none.
func (s *Store) LinkGitHub(ctx context.Context, userID string, profile GitHubProfile) (User, error) {
	if strings.TrimSpace(profile.ID) == "" || strings.TrimSpace(profile.Login) == "" {
		return User{}, errors.New("github profile requires id and login")
	}
	nowStamp := stamp(s.now().UTC())
	var user User
	err := s.inTx(ctx, func(tx querier) error {
		var owner string
		err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE github_id = ?`, profile.ID).Scan(&owner)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && owner != userID {
			return ErrAccountTaken
		}
		user, err = userInTx(ctx, tx, userID)
		if err != nil {
			return err
		}
		if user.GitHubID != "" && user.GitHubID != profile.ID {
			return ErrAlreadyLinked
		}
		user.GitHubID = profile.ID
		user.GitHubLogin = strings.TrimSpace(profile.Login)
		if avatar := sanitizeAvatarURL(profile.AvatarURL); avatar != "" {
			user.AvatarURL = avatar
		}
		if user.Name == "" {
			user.Name = truncateField(profile.Name, 256)
		}
		_, err = tx.ExecContext(ctx, `UPDATE users SET github_id = ?, github_login = ?, avatar_url = ?, name = ?, updated_at = ? WHERE id = ?`,
			user.GitHubID, user.GitHubLogin, user.AvatarURL, user.Name, nowStamp, user.ID)
		return err
	})
	return user, err
}

// LinkGitHubToken keeps a sealed personal access token for a member's GitHub
// account, proven by GitHub to be profile's. A member with no GitHub account
// gets profile's linked too, so they can sign in with it and own its issues.
func (s *Store) LinkGitHubToken(ctx context.Context, userID string, profile GitHubProfile, sealed string) (User, error) {
	if strings.TrimSpace(profile.ID) == "" || strings.TrimSpace(profile.Login) == "" || sealed == "" {
		return User{}, errors.New("a GitHub token needs the account it is for")
	}
	nowStamp := stamp(s.now().UTC())
	var user User
	err := s.inTx(ctx, func(tx querier) error {
		var owner string
		err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE github_id = ?`, profile.ID).Scan(&owner)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && owner != userID {
			return ErrAccountTaken
		}
		if user, err = userInTx(ctx, tx, userID); err != nil {
			return err
		}
		if user.GitHubID != "" && user.GitHubID != profile.ID {
			return ErrOtherGitHubAccount
		}
		user.GitHubID = profile.ID
		user.GitHubLogin = strings.TrimSpace(profile.Login)
		if avatar := sanitizeAvatarURL(profile.AvatarURL); avatar != "" && user.AvatarURL == "" {
			user.AvatarURL = avatar
		}
		if user.Name == "" {
			user.Name = truncateField(profile.Name, 256)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET github_id = ?, github_login = ?, avatar_url = ?, name = ?, updated_at = ? WHERE id = ?`,
			user.GitHubID, user.GitHubLogin, user.AvatarURL, user.Name, nowStamp, user.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM linked_accounts WHERE user_id = ? AND provider = ?`, userID, ProviderGitHub); err != nil {
			return err
		}
		email := strings.ToLower(strings.TrimSpace(profile.PrimaryEmail))
		return insertLinkedAccount(ctx, tx, LinkedAccount{
			UserID: userID, Provider: ProviderGitHub, Subject: profile.ID,
			Name: truncateField(user.GitHubLogin, 256), Email: truncateField(email, 320), Secret: sealed,
		}, nowStamp)
	})
	return user, err
}

// UnlinkGitHub takes a member's GitHub account, and any token for it, off
// theirs, when they can sign in with Microsoft or a password.
func (s *Store) UnlinkGitHub(ctx context.Context, userID string) error {
	return s.inTx(ctx, func(tx querier) error {
		user, err := userInTx(ctx, tx, userID)
		if err != nil {
			return err
		}
		if user.GitHubID == "" {
			return ErrNotFound
		}
		if !signInBesides(ctx, tx, user, ProviderGitHub) {
			return ErrLastSignIn
		}
		// The token was for the account going away.
		if _, err := tx.ExecContext(ctx, `DELETE FROM linked_accounts WHERE user_id = ? AND provider = ?`, userID, ProviderGitHub); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE users SET github_id = NULL, github_login = '', updated_at = ? WHERE id = ?`, stamp(s.now().UTC()), userID)
		return err
	})
}

// LinkAccount links account to its member, in place of any account of that
// kind they linked before: for Azure DevOps, in the same organization.
func (s *Store) LinkAccount(ctx context.Context, account LinkedAccount) error {
	if account.UserID == "" || strings.TrimSpace(account.Subject) == "" {
		return errors.New("a linked account needs a member and a subject")
	}
	if account.Provider != ProviderMicrosoft && account.Provider != ProviderAzureDevOps && account.Provider != ProviderAuth0 {
		return errors.New("unknown account provider " + account.Provider)
	}
	account.Organization = strings.TrimSpace(account.Organization)
	if (account.Provider == ProviderAzureDevOps) != (account.Organization != "") {
		return errors.New("an Azure DevOps account, and only it, is linked for an organization")
	}
	account.Name = truncateField(strings.TrimSpace(account.Name), 256)
	account.Email = truncateField(strings.ToLower(strings.TrimSpace(account.Email)), 320)
	nowStamp := stamp(s.now().UTC())
	return s.inTx(ctx, func(tx querier) error {
		var owner string
		err := tx.QueryRowContext(ctx, `SELECT user_id FROM linked_accounts WHERE provider = ? AND lower(organization) = lower(?) AND subject = ?`, account.Provider, account.Organization, account.Subject).Scan(&owner)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && owner != account.UserID {
			return ErrAccountTaken
		}
		if _, err := userInTx(ctx, tx, account.UserID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM linked_accounts WHERE user_id = ? AND provider = ? AND lower(organization) = lower(?)`, account.UserID, account.Provider, account.Organization); err != nil {
			return err
		}
		return insertLinkedAccount(ctx, tx, account, nowStamp)
	})
}

// UnlinkAccount takes a member's account of provider off theirs. A Microsoft
// or Auth0 account they sign in with stays unless they have another way to
// sign in.
func (s *Store) UnlinkAccount(ctx context.Context, userID, provider string) error {
	return s.inTx(ctx, func(tx querier) error {
		if provider == ProviderMicrosoft || provider == ProviderAuth0 {
			user, err := userInTx(ctx, tx, userID)
			if err != nil {
				return err
			}
			if hasLinkedAccount(ctx, tx, userID, provider) && !signInBesides(ctx, tx, user, provider) {
				return ErrLastSignIn
			}
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM linked_accounts WHERE user_id = ? AND provider = ?`, userID, provider)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// LinkedAccounts lists the accounts a member linked to theirs.
func (s *Store) LinkedAccounts(ctx context.Context, userID string) ([]LinkedAccount, error) {
	rows, err := s.q().QueryContext(ctx, `
		SELECT user_id, provider, subject, name, email, secret, organization, created_at, updated_at
		FROM linked_accounts WHERE user_id = ? ORDER BY provider, lower(organization)`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var accounts []LinkedAccount
	for rows.Next() {
		account, err := scanLinkedAccount(rows)
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, account)
	}
	return accounts, rows.Err()
}

// LinkedAccountOf is a member's linked account of provider: for Azure DevOps,
// the first by organization; LinkedAzureDevOps reads one organization's.
func (s *Store) LinkedAccountOf(ctx context.Context, userID, provider string) (LinkedAccount, error) {
	account, err := scanLinkedAccount(s.q().QueryRowContext(ctx, `
		SELECT user_id, provider, subject, name, email, secret, organization, created_at, updated_at
		FROM linked_accounts WHERE user_id = ? AND provider = ? ORDER BY lower(organization) LIMIT 1`, userID, provider))
	if errors.Is(err, sql.ErrNoRows) {
		return LinkedAccount{}, ErrNotFound
	}
	return account, err
}

// LinkedAzureDevOps is the Azure DevOps account a member linked for an
// organization.
func (s *Store) LinkedAzureDevOps(ctx context.Context, userID, organization string) (LinkedAccount, error) {
	account, err := scanLinkedAccount(s.q().QueryRowContext(ctx, `
		SELECT user_id, provider, subject, name, email, secret, organization, created_at, updated_at
		FROM linked_accounts WHERE user_id = ? AND provider = ? AND lower(organization) = lower(?)`,
		userID, ProviderAzureDevOps, strings.TrimSpace(organization)))
	if errors.Is(err, sql.ErrNoRows) {
		return LinkedAccount{}, ErrNotFound
	}
	return account, err
}

// UnlinkAzureDevOps takes the Azure DevOps account a member linked for an
// organization off theirs.
func (s *Store) UnlinkAzureDevOps(ctx context.Context, userID, organization string) error {
	res, err := s.q().ExecContext(ctx, `DELETE FROM linked_accounts WHERE user_id = ? AND provider = ? AND lower(organization) = lower(?)`,
		userID, ProviderAzureDevOps, strings.TrimSpace(organization))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AdoptAzureDevOpsOrganization files the Azure DevOps accounts linked before
// they were kept by organization under organization: the one Machinist was
// connected to, the only one they could be for.
func (s *Store) AdoptAzureDevOpsOrganization(ctx context.Context, organization string) error {
	organization = strings.TrimSpace(organization)
	if organization == "" {
		return nil
	}
	_, err := s.q().ExecContext(ctx, `UPDATE linked_accounts SET organization = ? WHERE provider = ? AND organization = ''`, organization, ProviderAzureDevOps)
	return err
}

// UserByLinkedEmail finds the active member whose linked account of one of
// providers, tried in order, signs in as email. It finds no one when two
// members could be meant.
func (s *Store) UserByLinkedEmail(ctx context.Context, email string, providers ...string) (string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return "", ErrNotFound
	}
	for _, provider := range providers {
		rows, err := s.q().QueryContext(ctx, `
			SELECT DISTINCT l.user_id FROM linked_accounts l JOIN users u ON u.id = l.user_id
			WHERE l.provider = ? AND l.email = ? AND u.disabled_at IS NULL`, provider, email)
		if err != nil {
			return "", err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return "", err
			}
			ids = append(ids, id)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return "", err
		}
		if len(ids) == 1 {
			return ids[0], nil
		}
		if len(ids) > 1 {
			return "", ErrNotFound
		}
	}
	return "", ErrNotFound
}

type rowScanner interface{ Scan(dest ...any) error }

func scanLinkedAccount(row rowScanner) (LinkedAccount, error) {
	var account LinkedAccount
	var created, updated string
	if err := row.Scan(&account.UserID, &account.Provider, &account.Subject, &account.Name, &account.Email, &account.Secret, &account.Organization, &created, &updated); err != nil {
		return LinkedAccount{}, err
	}
	account.CreatedAt = *parseTime(sql.NullString{String: created, Valid: true})
	account.UpdatedAt = *parseTime(sql.NullString{String: updated, Valid: true})
	return account, nil
}

func insertLinkedAccount(ctx context.Context, tx querier, account LinkedAccount, nowStamp string) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO linked_accounts(user_id, provider, subject, name, email, secret, organization, created_at, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		account.UserID, account.Provider, account.Subject, account.Name, account.Email, account.Secret, account.Organization, nowStamp, nowStamp)
	return err
}

func hasLinkedAccount(ctx context.Context, tx querier, userID, provider string) bool {
	var found int
	return tx.QueryRowContext(ctx, `SELECT 1 FROM linked_accounts WHERE user_id = ? AND provider = ?`, userID, provider).Scan(&found) == nil
}

// signInBesides reports whether a member can sign in some way other than
// except: "password", or the provider of a sign-in account.
func signInBesides(ctx context.Context, tx querier, user User, except string) bool {
	if except != ProviderGitHub && user.GitHubID != "" {
		return true
	}
	if except != "password" && hasPassword(ctx, tx, user.ID) {
		return true
	}
	for _, provider := range []string{ProviderMicrosoft, ProviderAuth0} {
		if except != provider && hasLinkedAccount(ctx, tx, user.ID, provider) {
			return true
		}
	}
	return false
}

// userInTx reads a member inside a transaction.
func userInTx(ctx context.Context, tx querier, id string) (User, error) {
	var (
		u                User
		githubID         sql.NullString
		disabled         sql.NullString
		created, updated string
	)
	err := tx.QueryRowContext(ctx, `
		SELECT id, role, github_id, github_login, email, name, avatar_url, invited_by, disabled_at, created_at, updated_at
		FROM users WHERE id = ?`, id,
	).Scan(&u.ID, &u.Role, &githubID, &u.GitHubLogin, &u.Email, &u.Name, &u.AvatarURL, &u.InvitedBy, &disabled, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, err
	}
	u.GitHubID = githubID.String
	u.DisabledAt = parseTime(disabled)
	u.CreatedAt = *parseTime(sql.NullString{String: created, Valid: true})
	u.UpdatedAt = *parseTime(sql.NullString{String: updated, Valid: true})
	return u, nil
}

// AccountSubjects maps each member who has an account at provider to that
// account's subject. Azure DevOps, linked once for each organization, is not
// asked for.
func (s *Store) AccountSubjects(ctx context.Context, provider string) (map[string]string, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT user_id, subject FROM linked_accounts WHERE provider = ?`, provider)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	subjects := map[string]string{}
	for rows.Next() {
		var userID, subject string
		if err := rows.Scan(&userID, &subject); err != nil {
			return nil, err
		}
		subjects[userID] = subject
	}
	return subjects, rows.Err()
}
