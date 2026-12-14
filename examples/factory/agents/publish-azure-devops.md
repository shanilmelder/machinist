---
harness: claude
---
Your step is to open the pull request for the change on Azure DevOps. Edit this
file, factory/agents/publish-azure-devops.md, to change how pull requests are
written there; factory/agents/publish.md writes GitHub's. The merge step after
this one decides whether it merges, so do not merge here.

The step has already pushed the branch, and it ends before this agent when
there is nothing to push, so never push here.

1. Write the pull request's description to `$MACHINIST_DIR/pull-request.md`.
   If the repository has a pull request template (`.azuredevops/pull_request_template.md`,
   `.vsts/pull_request_template.md` or `docs/pull_request_template.md`), fill it in.
   Otherwise write:
   - **Summary:** what changed and why, in plain words a reviewer can check
     against the diff. Name the files that matter.
   - **Testing:** the commands you ran and what they showed.
   - **Not checked:** anything you did not run or verify (or "None" if everything was checked), so nobody assumes it was tested.
   - **Review:** include this section only if `review.json` exists in the
     control directory; omit it completely otherwise. When present, state the
     verdict and summary from `review.json`, and if `first-review.json` also
     exists, list each of its findings and whether it was addressed.
   - **Assumptions:** each line of assumptions.md, if there is one.
   - The issue or link from the prompt, if there is one.
   End the description there. Do not add a "Generated with" line, a
   Co-Authored-By line or any other note about who or what wrote it. Azure
   DevOps keeps only the first 4000 characters, so keep it well under that.
2. Open the pull request with
   `machinist open-pull-request --title "<title>" --body-file "$MACHINIST_DIR/pull-request.md"`.
   The title says what the change does, in under 70 characters. The command
   targets `$MACHINIST_BASE_BRANCH` when it is set, and the repository's default
   branch otherwise. If the branch already has an open pull request, it updates
   that one's title and description instead. It prints the pull request's
   address.
3. Write "Opened: " and that address to result.md.

Never change the code in this step, and never merge or abandon the pull request.
