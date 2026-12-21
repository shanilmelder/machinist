# Azure DevOps

Machinist works on Azure Repos in dev.azure.com organizations as it does on GitHub: a job
clones the repository, an agent makes the change, the branch is pushed, a pull request opens,
the merge gate judges it, and the control plane completes the pull request once its checks
pass. GitHub and Azure DevOps repositories can sit side by side in one Machinist, and a work
item tagged in [Azure Boards](#azure-boards) starts a job, as a labeled GitHub issue does.

An organization on an older `https://<organization>.visualstudio.com` address works the same:
Machinist reaches it at `dev.azure.com/<organization>`, and takes links on either address.
Azure DevOps Server (on-premises) is not supported.

## Sign in

Machinist signs in to Azure DevOps in one of two ways. Choose one.

### A personal access token

Needs no administrator: Machinist acts as you.

1. In Azure DevOps, open **User settings → Personal access tokens → New token**.
2. Choose your organization only, not all accessible organizations.
3. Give it the **Code: Read & write** scope. Machinist reads branch policy checks with it too;
   if the setup page reports that it cannot read them, add **Build: Read**.
4. Set it in the control plane's environment as `AZURE_DEVOPS_PAT` (or the variable you name
   in `azure_devops.pat_env`).

With a token, pull requests, comments and merge gate tags appear as you, and the token reaches
every repository you can reach in the organization. Azure DevOps does not count a pull
request author's own vote, so a policy that requires reviewers still needs someone else.
Machinist cannot renew a personal access token: replace it before it expires.

### An Entra ID service principal

Gives Machinist its own identity and a new token for each run, which lasts about an hour. An
organization administrator adds it once.

1. Register an app in Microsoft Entra ID, such as **Machinist**, and create a client secret.
2. In Azure DevOps, open **Organization settings → Users → Add users**, add the app with
   **Basic** access, and give it **Contribute** and **Contribute to pull requests** on the
   repositories Machinist works on, and nothing else.
3. Put its tenant and client IDs in `config.yaml`, and the secret in the control plane's
   environment under the name you give `client_secret_env`.

The token reaches what the service principal can reach, so its permissions are what keep
Machinist to its repositories.

### A token for each person

People can bring their own personal access tokens, so their jobs' pull requests and comments
appear as them, and reach only what they can reach. The easiest way: each person adds their
token on **My Account → Linked accounts** (see [Linked accounts](sign-in.md#linked-accounts)).
Machinist checks it with Azure DevOps and keeps it encrypted, which needs
`MACHINIST_SECRET_KEY` on the control plane.

An admin can also put people's tokens in the control plane's environment instead, listed by
the GitHub login each person signs in to Machinist with. A token linked on My Account wins over
one here:

```yaml
azure_devops:
  organization: contoso
  user_pats:
    alice: AZURE_DEVOPS_PAT_ALICE   # the variable holding Alice's token
    bob: AZURE_DEVOPS_PAT_BOB
```

A job Alice owns uses her token alone, for everything: its clone and push, its pull request,
its checks and its merge. Where her token cannot reach the repository, the job fails; it
never borrows Machinist's own sign-in. Jobs owned by anyone else, and jobs that belong to no
one, such as automations, use Machinist's own sign-in.

Machinist's own sign-in may be left out when people bring tokens: with `user_pats`, or with
`own_tokens_only: true` for tokens linked on My Account. Jobs that no one with a token owns
then fail, saying so. Azure Boards still needs Machinist's own sign-in.

```yaml
azure_devops:
  organization: contoso
  own_tokens_only: true   # no pat_env: every job signs in as its owner
```

The setup page tries each person's token and names the ones Azure DevOps refuses. A token
expires on the date its owner chose: they make a new one, and it replaces the old one under the
same variable.

## Configure

```yaml
azure_devops:
  organization: contoso
  repositories:                   # optional: project/repository, or a clone address
    - Platform/api
    - https://dev.azure.com/contoso/My%20Project/_git/web
  # pat_env: AZURE_DEVOPS_PAT     # the default
  # user_pats:                    # a token for each person, by GitHub login
  #   alice: AZURE_DEVOPS_PAT_ALICE
  # service_principal:            # instead of a personal access token
  #   tenant_id: 00000000-0000-0000-0000-000000000000
  #   client_id: 00000000-0000-0000-0000-000000000000
  #   client_secret_env: AZURE_DEVOPS_CLIENT_SECRET
  # merge_strategy: squash        # squash, noFastForward, rebase or rebaseMerge
  # commit_name: Machinist        # who runs commit as; set both or neither
  # commit_email: machinist@contoso.com
```

Azure DevOps is on once `organization` is set. Machinist writes each repository in full, as
`dev.azure.com/contoso/Platform/api`: that is its name in projects, automations, the run API
and job pages. Create a [project](projects.md) for each one before starting jobs. Changing
`azure_devops` needs a restart. The setup page shows whether Machinist can sign in and reach
each repository.

Repositories can also be added on **Settings → Repositories**, with no restart: paste the
repository's Azure Repos link, such as `https://dev.azure.com/contoso/Platform/_git/api`.
Machinist checks that it reaches the repository, signing in as the person adding it when they
have a token in `user_pats` or linked on My Account.

### Repositories in other organizations

A repository may be in another organization than `organization`: list it in full, or paste
its link on **Settings → Repositories**, such as
`https://dev.azure.com/fabrikam/Platform/_git/api`. `pat_env`, `service_principal`,
`user_pats` and `boards` are for `organization` alone; another organization has its own
[Azure Boards](#another-organizations-boards). Work in another organization signs
in with its owner's token for that organization, which each person links on **My Account →
Azure DevOps → Add organization**. A person is a different account in each organization, so
they link a token for each, made while signed in to that organization.

Work no one linked a token for, such as a job whose owner has none or an automation with no
owner, signs in with Machinist's own token for the organization, when `organizations` gives it
one:

```yaml
azure_devops:
  organization: contoso
  pat_env: AZURE_DEVOPS_PAT
  organizations:
    fabrikam:
      pat_env: AZURE_DEVOPS_PAT_FABRIKAM
```

Make that token in the other organization, signed in as an account there, with the same scopes
as `pat_env`'s, and set the variable it names in the control plane's environment. The setup
page checks each one. Without one, a job in that organization whose owner linked no token for
it fails, saying so, and a repository there is added without a check when the person adding it
has none.

`github.auto_merge`, `github.steward_retries` and the [merge policy](merge-policies.md) apply
to Azure DevOps pull requests too. Without `commit_name`, runs commit as `github.handle`.

## What a job does there

- **Checkout** clones with `git` (GitHub's uses `gh`). A run gets its token from the control
  plane; runners need no Azure DevOps setting. Git sends the token only to the job's
  repository, from the environment, never from a file or a remote URL. Steps see
  `MACHINIST_FORGE=azure-devops`, the clone address as `MACHINIST_REPO_URL`, and the token as
  `AZURE_DEVOPS_TOKEN`.
- **Publish** runs `agents/publish-azure-devops.md`, which opens the pull request with
  `machinist open-pull-request`. Azure DevOps keeps the first 4000 characters of a
  description.
- **Merge** tags the pull request with the merge gate's verdict and posts it as a closed
  thread, so a "resolve all comments" policy never waits on Machinist.
- **Checks** are the pull request's build and status policies. Other policies, such as
  required reviewers, are not checks: Azure DevOps refuses to complete the pull request while
  they are unmet, and Machinist leaves it open with Azure DevOps' reason.
- **Completing** the pull request names the commit the merge gate judged, so a later push
  stops the merge. Azure DevOps cannot bring a branch up to date with its target, and never
  reports one as behind; a merge conflict goes to PR Steward as it does on GitHub.

## Factories from before Azure DevOps

A new install starts with the scripts and agents Azure DevOps needs. A factory imported
before them keeps its own, which clone and publish with `gh` alone. Bring these from the
[starter factory](../examples/factory) in Settings → Pipelines and agents:
`scripts/checkout.sh`, `scripts/checkout-worktree.sh`, `scripts/publish.sh` and
`agents/publish-azure-devops.md`. Their GitHub steps are unchanged.

## Runners

Local and Docker runners need nothing more. A [Kubernetes runner](runners.md#kubernetes-runner)
needs `dev.azure.com` in its `allowed_hosts`.

`machinist runner check` checks an Azure DevOps repository with a token of its own, since a
run gets its token from the control plane. Set one that can read the repository, then pass
its link:

```sh
AZURE_DEVOPS_PAT=<token> machinist runner check --repo https://dev.azure.com/contoso/Platform/_git/api
```

## Azure Boards

A work item tagged `machinist` by an allowed person starts a job in the repository its area
path or project maps to, as a labeled [GitHub issue](github-issues.md) does.

```yaml
azure_devops:
  organization: contoso
  boards:
    allowed_users: [alice@contoso.com]   # who may hand work over, by sign-in email
    projects:                            # a project's work items
      Platform: dev.azure.com/contoso/Platform/api
    area_paths:                          # an area and every area under it
      'Platform\Web': owner/web         # GitHub repositories work too
    # tag: machinist
    # in_progress_tag: in-progress
    # pipeline: default
    # poll_seconds: 60
    # max_jobs_per_hour: 10           # for each team; a team can set its own
```

Machinist signs in to Azure Boards as itself, so `boards` needs its own sign-in, and a
personal access token needs **Work Items: Read & write** too. So does each person's token,
for [plans](#plans) filed in their jobs. A service principal needs to
edit work items in the projects it reads. Each repository must be connected.

- **Routing**: the deepest listed area path that holds the work item wins, then its project.
  Write GitHub repositories as `owner/name` and Azure DevOps ones in full.
- **Who**: Machinist reads the work item's history for who last added the tag. A tag added by
  anyone else, or taken off since, starts nothing. With [teams](teams.md) on, the work item
  must also carry one team's tag, and whoever added the trigger tag must be in that team.
- **What the agent reads**: the title, the description, and the repro steps and acceptance
  criteria when there are any. A Bug runs as a bug fix, and a `pipeline:<name>` tag picks the
  pipeline.
- **As the job goes**, Machinist comments on the work item and moves it along its process:
  to the first *In Progress* state when the job starts, back to the first *Proposed* state
  when it ends with no pull request or fails, and to the first *Completed* state, without the
  tag, when the pull request merges. Its comments end with *Posted by Machinist*.
- **Assigned To**: as the job starts, a work item assigned to no one is assigned to the
  member whose job it is, as the Azure DevOps account they linked for that organization on
  **My Account**, in the same change that moves it to *In Progress*. Otherwise a process that
  assigns whoever activates a work item, as Agile's does, would assign it to the person whose
  token Machinist uses. A work item someone already assigned keeps its assignee. When the
  owner has no linked account, or the organization refuses it, the work item moves anyway and
  the start comment says why.
- **Replies**: a comment by an allowed person on a work item with a job runs the job again,
  with the comment.
- **Stopping**: taking the tag off, or moving the work item to a Resolved, Completed or Removed
  state, cancels a running job.

A job from Azure Boards belongs to the member who tagged the work item, when that member has
linked that Azure DevOps account, with its token, on **My Account** (see [Linked accounts](sign-in.md#linked-accounts)). It then uses their token
and their runner, as their other jobs do. A work item tagged by someone with no linked
account starts a job that belongs to no one, which uses Machinist's own sign-in and the
shared runners.

### Another organization's Boards

An organization in `organizations` takes its own `boards`, read with Machinist's token for
it, with the same settings and the same rules:

```yaml
azure_devops:
  organization: contoso
  pat_env: AZURE_DEVOPS_PAT
  organizations:
    fabrikam:
      pat_env: AZURE_DEVOPS_PAT_FABRIKAM   # needs Work Items: Read & write too
      boards:
        allowed_users: [alice@fabrikam.com]
        projects:
          Platform: dev.azure.com/fabrikam/Platform/api
```

Each organization's Boards is read on its own, so work item 7 in one is never work item 7 in
another. Its jobs show as *Azure Boards · fabrikam*. Who tagged a work item is matched to the
Azure DevOps account a member linked, in any organization, by its email.

### Plans

The [`plan-to-issues`](pipelines.md#plan-then-file-issues) pipeline works on Azure DevOps
repositories too. Its `file-issues` step files each task of the approved plan as a work item
in the repository's project, with the job's own token:

- **Type**: the project process's type for product work: *User Story* (Agile), *Product
  Backlog Item* (Scrum), *Requirement* (CMMI) or *Issue* (Basic). Set the pipeline's
  `work_item_type` input for another, such as `Task`; a type the project lacks fails the step
  and names the types it has.
- **Links**: a task links the work items it waits on as its **Predecessors**, and the work item
  the job came from, if any, as its **Parent**. Its description says what it waits on too.
- **Text**: the task's text, in Markdown where the organization keeps descriptions in
  Markdown, and else as plain HTML.
- **Templates**: a template's `title` prefix applies, and its `labels` become tags, without
  the `machinist` tag, so a task that waits is not started early. Its `assignees` are left off:
  assign work items in Azure Boards.
- **Teams**: with [teams](teams.md#plans) on, each work item is also tagged with its task's
  team: the one its `Team:` line names, or the plan's team. It starts for that team. A task's
  `Tags:` line adds tags to its work item only, such as a module tag; the `machinist` tag is
  left off.
- **Again**: a task whose title an open work item of that type already has keeps it, so filing
  again files nothing twice.

Machinist then starts each work item once the work items it waits on are done, as it does for
GitHub issues: the ones that wait on nothing at once, the rest as their pull requests merge. A
work item in a *Resolved*, *Completed* or *Removed* state counts as done, whoever moved it, so
remove one to skip it. Starting one tags it `machinist` and moves it to *In Progress*, and the
job belongs to the person whose plan filed it, or with [teams](teams.md#plans) on, to the
member of the work item's team who approved it. The work item is assigned to them, as above. This needs the project's repository among
the routes of its organization's `boards`, so Machinist watches it on Azure Boards; without
them, the work items are filed and nothing starts them.

## Agents and MCP

Agents in an Azure DevOps job have no `gh`. To let them read work items, pipelines or pull
request threads, give them an Azure DevOps MCP server through the factory's
[MCP servers](factory.md#tools-and-mcp-servers), with `${AZURE_DEVOPS_TOKEN}` for its
credentials where the server takes a token.
