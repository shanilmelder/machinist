package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/owainlewis/machinist/internal/azdo"
	"github.com/owainlewis/machinist/internal/forge"
	"github.com/owainlewis/machinist/internal/ship"
	"github.com/spf13/cobra"
)

// runHost is the code host a step's run is on: MACHINIST_FORGE, which runs on
// Azure DevOps set, or GitHub.
func runHost() forge.Provider {
	if forge.Provider(os.Getenv("MACHINIST_FORGE")) == forge.AzureDevOps {
		return forge.AzureDevOps
	}
	return forge.GitHub
}

// azureRun is the Azure DevOps client and repository of the run a step is
// in, signed with the run's own token.
func azureRun() (*azdo.Client, forge.Repo, error) {
	token := strings.TrimSpace(os.Getenv("AZURE_DEVOPS_TOKEN"))
	if token == "" {
		return nil, forge.Repo{}, errors.New("AZURE_DEVOPS_TOKEN is not set; run this inside a step of an Azure DevOps job")
	}
	repo, err := forge.ParseRepo(os.Getenv("MACHINIST_REPO"))
	if err != nil {
		return nil, forge.Repo{}, err
	}
	if repo.Provider != forge.AzureDevOps {
		return nil, forge.Repo{}, fmt.Errorf("%s is not an Azure DevOps repository", repo)
	}
	return azdo.New(azdo.Token(token)), repo, nil
}

// runPullRequests reaches the pull requests of the run a step is in.
func runPullRequests() (ship.PullRequests, error) {
	if runHost() != forge.AzureDevOps {
		return ship.GitHubPullRequests{GH: runGH}, nil
	}
	client, repo, err := azureRun()
	if err != nil {
		return nil, err
	}
	return ship.AzureDevOpsPullRequests{Client: client, Repo: repo}, nil
}

// newOpenPullRequestCommand opens the job's pull request on Azure DevOps,
// where there is no gh. On GitHub, agents use gh pr create.
func newOpenPullRequestCommand(options *commandOptions) *cobra.Command {
	var title, bodyFile, base string
	command := &cobra.Command{
		Use:   "open-pull-request",
		Short: "Open the job's pull request on Azure DevOps, inside a step",
		Long: "Open a pull request from $MACHINIST_BRANCH, ready for review, into --base, else $MACHINIST_BASE_BRANCH, else " +
			"the repository's default branch. If the branch already has an open pull request, its title and description " +
			"are replaced instead. Prints the pull request's address. Azure DevOps keeps the first 4000 characters of a " +
			"description. For Azure DevOps jobs only: on GitHub, use gh pr create.",
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			if runHost() != forge.AzureDevOps {
				return errors.New("this job is on GitHub: open its pull request with gh pr create")
			}
			title = strings.TrimSpace(title)
			if title == "" {
				return errors.New("--title is required")
			}
			var description string
			if bodyFile != "" {
				body, err := os.ReadFile(bodyFile)
				if err != nil {
					return err
				}
				description = string(body)
			}
			branch := os.Getenv("MACHINIST_BRANCH")
			if branch == "" {
				return errors.New("MACHINIST_BRANCH is not set; run this inside a step")
			}
			if base == "" {
				base = os.Getenv("MACHINIST_BASE_BRANCH")
			}
			client, repo, err := azureRun()
			if err != nil {
				return err
			}
			address, opened, err := ship.OpenPullRequest(command.Context(), client, repo, branch, base, title, description)
			if err != nil {
				return err
			}
			if !opened {
				fmt.Fprintln(options.stderr, "Updated the open pull request")
			}
			fmt.Fprintln(options.stdout, address)
			return nil
		},
	}
	command.Flags().StringVar(&title, "title", "", "the pull request's title")
	command.Flags().StringVar(&bodyFile, "body-file", "", "a file holding the pull request's description, in Markdown")
	command.Flags().StringVar(&base, "base", "", "the branch to merge into")
	return command
}
