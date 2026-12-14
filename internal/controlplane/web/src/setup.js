// The setup checklist's words, kept apart from the page so they can be tested.

// missingSteps lists the required checks that fail.
export function missingSteps(setup) {
  return (setup?.checks || []).filter(check => check.required && !check.ok);
}

// setupLine says how far setup has got, in one short sentence.
export function setupLine(setup) {
  const required = (setup?.checks || []).filter(check => check.required);
  const done = required.filter(check => check.ok).length;
  if (done === required.length) return "Machinist is ready to take jobs.";
  return `${done} of ${required.length} required steps are done.`;
}

// repoName turns what a person typed or pasted into the name Machinist
// gives a repository: owner/name on GitHub, and
// dev.azure.com/organization/project/name on Azure DevOps. It returns "" when
// the text is not a repository.
export function repoName(text) {
  const value = text.trim().replace(/^https?:\/\/github\.com\//i, "").replace(/\.git$/i, "").replace(/\/+$/, "");
  const azure = azureRepoName(value);
  if (azure !== null) return azure;
  return /^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}\/[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$/.test(value) ? value : "";
}

// azureRepoName reads an Azure Repos clone or web address, or a full name. It
// returns null for text that is not about Azure DevOps at all, and "" for an
// Azure DevOps address that names no repository.
function azureRepoName(value) {
  let parts;
  const devAzure = /^(?:https:\/\/(?:[^@/]+@)?)?dev\.azure\.com\/(.*)$/i.exec(value);
  const visualStudio = /^https:\/\/(?:[^@/]+@)?([^./@]+)\.visualstudio\.com\/(.*)$/i.exec(value);
  if (devAzure) parts = devAzure[1].split("/");
  else if (visualStudio) {
    // The older address of an organization: organization.visualstudio.com.
    parts = [visualStudio[1], ...visualStudio[2].split("/")];
    if (parts.length > 1 && parts[1].toLowerCase() === "defaultcollection") parts.splice(1, 1);
  } else return null;
  if (parts.length === 4 && parts[2] === "_git") parts = [parts[0], parts[1], parts[3]];
  // A repository named for its project may leave the project out.
  else if (parts.length === 3 && parts[1] === "_git") parts = [parts[0], parts[2], parts[2]];
  if (parts.length !== 3) return "";
  try {
    parts = parts.map(part => decodeURIComponent(part).trim());
  } catch {
    return "";
  }
  const [organization, project, name] = parts;
  if (!/^[A-Za-z0-9](?:[A-Za-z0-9-]{0,48}[A-Za-z0-9])?$/.test(organization)) return "";
  if (![project, name].every(part => /^[A-Za-z0-9 ._-]{1,128}$/.test(part) && !part.startsWith("_"))) return "";
  return `dev.azure.com/${organization}/${project}/${name}`;
}

// azureConnected is true when the control plane is connected to Azure DevOps.
export function azureConnected(setup) {
  return (setup?.checks || []).some(check => check.name === "Azure DevOps");
}

// shouldOpenSetup is true when someone opens the app at its start page and a
// required step is missing, so a new install starts on the Settings overview.
export function shouldOpenSetup(setup, hash) {
  return missingSteps(setup).length > 0 && ["", "#", "#/", "#/dashboard"].includes(hash);
}

// settingsNeedAttention is true when a required setup step is missing.
export function settingsNeedAttention(setup) {
  return missingSteps(setup).length > 0;
}
