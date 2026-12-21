package tickets

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
)

// Auth0Profile is who an Auth0 sign-in proved someone to be, and what Auth0
// says they may do in Machinist.
type Auth0Profile struct {
	// Subject is Auth0's lasting user ID, such as auth0|65f… or
	// google-oauth2|10….
	Subject string
	Name    string
	Email   string
	// EmailVerified is whether Auth0 vouches that the person holds Email.
	EmailVerified bool
	// Role is the Machinist role their Auth0 roles give them: admin, member
	// or viewer.
	Role string
	// Teams are the Machinist teams, by name or label, Auth0 puts them in.
	// Nil leaves their teams to Machinist.
	Teams []string
}

// Auth0LoginResult is a resolved Auth0 sign-in, and what it changed.
type Auth0LoginResult struct {
	GitHubLoginResult
	// RoleWas is the member's role before Auth0's replaced it, or "" when it
	// did not change.
	RoleWas string
	// Joined and Left are the IDs of the teams Auth0 put the member in and
	// took them out of.
	Joined, Left []string
}

// ResolveAuth0Login finds or makes the member an Auth0 sign-in is for, then
// gives them the role, and the teams, Auth0 says. In order:
//  1. the member whose account it is;
//  2. the one member whose email is the verified email Auth0 gave, if they
//     have no Auth0 account yet, so members keep their history when an
//     instance moves to Auth0;
//  3. the one-time bootstrap admin, "email:<verified email>";
//  4. a pending email invite: the one whose link the person followed, which
//     proves they hold its address, or else one for their verified email.
//
// Anyone else is ErrNotInvited: Auth0 decides what members may do, and
// Machinist's admins who may come in.
func (s *Store) ResolveAuth0Login(ctx context.Context, profile Auth0Profile, bootstrapAdmin, inviteID string) (Auth0LoginResult, error) {
	subject := strings.TrimSpace(profile.Subject)
	if subject == "" {
		return Auth0LoginResult{}, errors.New("auth0 profile requires a subject")
	}
	if !ValidUserRole(profile.Role) {
		return Auth0LoginResult{}, errors.New("auth0 profile requires a role")
	}
	name := truncateField(strings.TrimSpace(profile.Name), 256)
	email := truncateField(NormalizeEmail(profile.Email), 320)
	verified := ""
	if profile.EmailVerified {
		verified = email
	}
	now := s.now().UTC()
	nowStamp := stamp(now)
	var result Auth0LoginResult
	var retErr error
	err := s.inTx(ctx, func(tx querier) error {
		if _, err := tx.ExecContext(ctx, `UPDATE auth_state SET id = id WHERE id = 1`); err != nil {
			return err
		}
		user, outcome, err := auth0Member(ctx, tx, subject, verified)
		if err != nil {
			return err
		}
		if outcome == "" {
			user, outcome, err = s.admitAuth0Member(ctx, tx, profile.Role, verified, bootstrapAdmin, inviteID, User{Email: email, Name: name}, &result)
			if err != nil {
				return err
			}
		}
		switch outcome {
		case "":
			result.Outcome, retErr = "denied_not_invited", ErrNotInvited
			return nil
		case "disabled":
			result.User, result.Outcome, retErr = user, "denied_disabled", ErrUserDisabled
			return nil
		}
		if outcome == "existing" {
			if _, err := tx.ExecContext(ctx, `UPDATE linked_accounts SET name = ?, email = ?, updated_at = ? WHERE provider = ? AND subject = ?`, name, email, nowStamp, ProviderAuth0, subject); err != nil {
				return err
			}
		} else if err := insertLinkedAccount(ctx, tx, LinkedAccount{UserID: user.ID, Provider: ProviderAuth0, Subject: subject, Name: name, Email: email}, nowStamp); err != nil {
			return err
		}
		if outcome == "linked" || outcome == "existing" {
			if user.Role != profile.Role {
				result.RoleWas = user.Role
				user.Role = profile.Role
			}
			// A member who signs in with GitHub too keeps GitHub's profile.
			if user.GitHubID == "" {
				user.Name, user.Email = name, email
			}
			if _, err := tx.ExecContext(ctx, `UPDATE users SET role = ?, name = ?, email = ?, updated_at = ? WHERE id = ?`, user.Role, user.Name, user.Email, nowStamp, user.ID); err != nil {
				return err
			}
			user.UpdatedAt = now
		}
		if profile.Teams != nil {
			if result.Joined, result.Left, err = syncTeams(ctx, tx, user.ID, profile.Teams, nowStamp); err != nil {
				return err
			}
		}
		result.User, result.Outcome = user, outcome
		return nil
	})
	if err != nil {
		return Auth0LoginResult{}, err
	}
	return result, retErr
}

// auth0Member is the member an Auth0 sign-in is for, if there is one already:
// outcome "existing" for the one who has the account, "linked" for the one
// member who has its verified email and no Auth0 account, "disabled" for
// either if they were disabled, and "" for no one.
func auth0Member(ctx context.Context, tx querier, subject, verifiedEmail string) (User, string, error) {
	var userID string
	err := tx.QueryRowContext(ctx, `SELECT user_id FROM linked_accounts WHERE provider = ? AND subject = ?`, ProviderAuth0, subject).Scan(&userID)
	outcome := "existing"
	if errors.Is(err, sql.ErrNoRows) {
		if verifiedEmail == "" {
			return User{}, "", nil
		}
		ids, err := queryStrings(ctx, tx, `
			SELECT u.id FROM users u
			WHERE lower(u.email) = ? AND NOT EXISTS (SELECT 1 FROM linked_accounts a WHERE a.user_id = u.id AND a.provider = ?)`,
			verifiedEmail, ProviderAuth0)
		if err != nil || len(ids) != 1 {
			return User{}, "", err
		}
		userID, outcome = ids[0], "linked"
	} else if err != nil {
		return User{}, "", err
	}
	user, err := userInTx(ctx, tx, userID)
	if err != nil {
		return User{}, "", err
	}
	if user.DisabledAt != nil {
		return user, "disabled", nil
	}
	return user, outcome, nil
}

// admitAuth0Member makes a member for someone Machinist lets in by
// bootstrap_admin or an invite, and links their Auth0 account: outcome
// "bootstrapped" or "invited", or "" when nothing lets them in.
func (s *Store) admitAuth0Member(ctx context.Context, tx querier, role, verifiedEmail, bootstrapAdmin, inviteID string, user User, result *Auth0LoginResult) (User, string, error) {
	nowStamp := stamp(s.now().UTC())
	outcome := ""
	var invite Invite
	var bootstrappedAt sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT bootstrapped_at FROM auth_state WHERE id = 1`).Scan(&bootstrappedAt); err != nil {
		return User{}, "", err
	}
	if !bootstrappedAt.Valid && verifiedEmail != "" && strings.EqualFold(bootstrapAdmin, "email:"+verifiedEmail) {
		outcome = "bootstrapped"
		user.InvitedBy = "bootstrap"
	} else {
		var err error
		if invite, err = pendingAuth0Invite(ctx, tx, inviteID, verifiedEmail, nowStamp); err != nil || invite.ID == "" {
			return User{}, "", err
		}
		outcome = "invited"
		user.InvitedBy = invite.CreatedBy
	}
	idHex, err := randomHex(16)
	if err != nil {
		return User{}, "", err
	}
	user.ID, user.Role = "usr_"+idHex, role
	user.CreatedAt, user.UpdatedAt = s.now().UTC(), s.now().UTC()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO users(id, role, github_id, github_login, email, name, avatar_url, invited_by, created_at, updated_at)
		VALUES(?, ?, NULL, '', ?, ?, '', ?, ?, ?)`,
		user.ID, user.Role, user.Email, user.Name, user.InvitedBy, nowStamp, nowStamp,
	); err != nil {
		return User{}, "", err
	}
	if outcome == "bootstrapped" {
		if _, err := tx.ExecContext(ctx, `UPDATE auth_state SET bootstrapped_at = ? WHERE id = 1 AND bootstrapped_at IS NULL`, nowStamp); err != nil {
			return User{}, "", err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `UPDATE invites SET accepted_by = ?, accepted_at = ? WHERE id = ?`, user.ID, nowStamp, invite.ID); err != nil {
			return User{}, "", err
		}
		result.InviteID = invite.ID
	}
	return user, outcome, nil
}

// pendingAuth0Invite is the email invite an Auth0 sign-in accepts: the one
// whose link the person followed, else the newest for their verified email.
// Invites for a GitHub login are for that GitHub account alone.
func pendingAuth0Invite(ctx context.Context, tx querier, inviteID, verifiedEmail, nowStamp string) (Invite, error) {
	var where string
	var arg string
	switch {
	case inviteID != "":
		where, arg = `id = ?`, inviteID
	case verifiedEmail != "":
		where, arg = `lower(email) = ?`, verifiedEmail
	default:
		return Invite{}, nil
	}
	var invite Invite
	err := tx.QueryRowContext(ctx, `
		SELECT id, role, github_login, email, created_by FROM invites
		WHERE `+where+` AND github_login = '' AND email <> '' AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > ?
		ORDER BY created_at DESC, id DESC LIMIT 1`,
		arg, nowStamp,
	).Scan(&invite.ID, &invite.Role, &invite.GitHubLogin, &invite.Email, &invite.CreatedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return Invite{}, nil
	}
	return invite, err
}

// syncTeams puts a member in exactly the teams named, by name or label, and
// returns the IDs of those they joined and left. Names of no team are left
// out: an admin makes the team in Machinist first.
func syncTeams(ctx context.Context, tx querier, userID string, names []string, nowStamp string) (joined, left []string, err error) {
	wanted := make(map[string]bool, len(names))
	for _, name := range names {
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
			wanted[name] = true
		}
	}
	all, err := teams(ctx, tx, ``)
	if err != nil {
		return nil, nil, err
	}
	for _, team := range all {
		want := wanted[strings.ToLower(team.Name)] || wanted[strings.ToLower(team.Label)]
		has := slices.Contains(team.Members, userID)
		switch {
		case want && !has:
			if _, err := tx.ExecContext(ctx, `INSERT INTO team_members(team_id, user_id, added_by, created_at) VALUES(?, ?, ?, ?)`, team.ID, userID, "auth0", nowStamp); err != nil {
				return nil, nil, err
			}
			joined = append(joined, team.ID)
		case has && !want:
			if _, err := tx.ExecContext(ctx, `DELETE FROM team_members WHERE team_id = ? AND user_id = ?`, team.ID, userID); err != nil {
				return nil, nil, err
			}
			left = append(left, team.ID)
		}
	}
	return joined, left, nil
}

// queryStrings reads one text column from every row a query returns.
func queryStrings(ctx context.Context, q querier, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}
