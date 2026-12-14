// Links to a repository and its pull requests on the host that holds it.
// Machinist writes GitHub repositories owner/name and Azure DevOps ones
// dev.azure.com/organization/project/name.

const azurePrefix = "dev.azure.com/";

function azureParts(repo) {
  if (!String(repo || "").toLowerCase().startsWith(azurePrefix)) return null;
  const parts = String(repo).slice(azurePrefix.length).split("/");
  return parts.length === 3 ? parts : null;
}

export function repoURL(repo) {
  const azure = azureParts(repo);
  if (azure) {
    const [organization, project, name] = azure.map(encodeURIComponent);
    return `https://dev.azure.com/${organization}/${project}/_git/${name}`;
  }
  return `https://github.com/${repo}`;
}

export function pullRequestURL(repo, number) {
  if (!repo || !number) return "";
  return azureParts(repo) ? `${repoURL(repo)}/pullrequest/${number}` : `${repoURL(repo)}/pull/${number}`;
}
