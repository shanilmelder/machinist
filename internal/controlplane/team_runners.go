package controlplane

import (
	"cmp"
	"context"
	"slices"

	"github.com/owainlewis/machinist/internal/azdo"
	"github.com/owainlewis/machinist/internal/forge"
	"github.com/owainlewis/machinist/internal/tickets"
)

// canAct says whether Machinist has accounts to run a job on repository as
// userID: nil when it has. It reads which accounts there are, and never makes
// a token. A runner shared with its owner's teams takes a teammate's job only
// when its owner can act, so the job never borrows its own owner's accounts
// on a teammate's machine.
func (s *Server) canAct(ctx context.Context, userID, repository string) error {
	if forge.ProviderOf(repository) == forge.AzureDevOps {
		if s.azure == nil {
			return errNoAzureDevOps
		}
		repo, err := forge.ParseRepo(repository)
		if err != nil {
			return err
		}
		_, _, err = s.azure.forOwner(azdo.ForOrganization(ctx, repo.Owner), userID, repo.Owner)
		return err
	}
	s.mu.RLock()
	apps := s.githubApps
	s.mu.RUnlock()
	if apps == nil {
		// Runs use their runner's GH_TOKEN.
		return nil
	}
	_, _, err := apps.forOwner(ctx, userID)
	return err
}

// claimRules decide which runners may take a queued job, as Engine.Assign
// does, for saying why a job waits. A job's owner's own runner comes first
// when it is free, which never keeps a job waiting, so it is left out.
type claimRules struct {
	server *Server
	// withRunners is the people with runners of their own.
	withRunners map[string]bool
	// teams are the team IDs of each person with a runner shared with their
	// teams, read once each.
	teams map[string][]string
	// acts says, for a person and a repository, whether Machinist can run a
	// job as them.
	acts map[string]bool
}

func (s *Server) newClaimRules(ctx context.Context) (*claimRules, error) {
	withRunners, err := s.store.UsersWithRunners(ctx)
	if err != nil {
		return nil, err
	}
	return &claimRules{server: s, withRunners: withRunners, teams: map[string][]string{}, acts: map[string]bool{}}, nil
}

// runnerTeams are the IDs of the teams a runner's owner shares it with:
// theirs, while teams are on and the runner is shared with them.
func (c *claimRules) runnerTeams(ctx context.Context, runner tickets.Runner) ([]string, error) {
	if !runner.TeamShared || runner.OwnerUserID == "" {
		return nil, nil
	}
	if ids, ok := c.teams[runner.OwnerUserID]; ok {
		return ids, nil
	}
	ids := []string{}
	on, err := c.server.store.TeamsEnabled(ctx)
	if err != nil {
		return nil, err
	}
	if on {
		teams, err := c.server.store.UserTeams(ctx, runner.OwnerUserID)
		if err != nil {
			return nil, err
		}
		for _, team := range teams {
			ids = append(ids, team.ID)
		}
	}
	c.teams[runner.OwnerUserID] = ids
	return ids, nil
}

func (c *claimRules) canAct(ctx context.Context, userID, repository string) bool {
	key := userID + "\x00" + repository
	if ok, seen := c.acts[key]; seen {
		return ok
	}
	c.acts[key] = c.server.canAct(ctx, userID, repository) == nil
	return c.acts[key]
}

// allowed keeps the runners that may take a job owned by owner (empty for no
// one), of team, on repository. unable names the people whose runners,
// shared with the job's team, would take it but whom Machinist has no
// accounts to run it as.
func (c *claimRules) allowed(ctx context.Context, runners []tickets.Runner, owner, team, repository string) (allowed []tickets.Runner, unable []string, err error) {
	job := tickets.JobOwner{UserID: owner, TeamID: team, HasRunner: c.withRunners[owner]}
	for _, runner := range runners {
		teams, err := c.runnerTeams(ctx, runner)
		if err != nil {
			return nil, nil, err
		}
		ok, acting := tickets.MayClaim(tickets.RunnerOwner{UserID: runner.OwnerUserID, Shareable: runner.Shareable, TeamShared: runner.TeamShared}, teams, job)
		if !ok {
			continue
		}
		if acting != "" && !c.canAct(ctx, acting, repository) {
			if !slices.Contains(unable, acting) {
				unable = append(unable, acting)
			}
			continue
		}
		allowed = append(allowed, runner)
	}
	return allowed, unable, nil
}

// personName is how the web app names a person: their name, else their
// GitHub login, else their email.
func personName(user tickets.User) string {
	return cmp.Or(user.Name, user.GitHubLogin, user.Email, user.ID)
}

// personNames names each user by ID, as personName does.
func (s *Server) personNames(ctx context.Context) (map[string]string, error) {
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(users))
	for _, user := range users {
		names[user.ID] = personName(user)
	}
	return names, nil
}
