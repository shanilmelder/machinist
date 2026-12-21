// What My Account and the sign-in page say about the accounts people sign in
// and work with: GitHub, Microsoft, Auth0 and Azure DevOps.

export const providerNames = {
  password: "Email and password",
  github: "GitHub",
  microsoft: "Microsoft",
  auth0: "Auth0",
  azure_devops: "Azure DevOps",
};

const linkedMessages = {
  github: "GitHub is linked. You can sign in with it too.",
  microsoft: "Your Microsoft account is linked. You can sign in with it too.",
  auth0: "Your Auth0 account is linked. You can sign in with it too.",
};

const linkErrors = {
  account_taken: "That account is already linked to another member of this Machinist.",
  already_linked: "You already have an account of that kind linked. Unlink it first.",
  tenant: "That Microsoft account's organization is not allowed to sign in here.",
  link_failed: "The account could not be linked. Try again.",
};

// accountNotice reads what a hash such as #/settings/account?linked=github
// says just happened, or null when it says nothing.
export function accountNotice(hash) {
  const queryIndex = hash.indexOf("?");
  if (queryIndex < 0) return null;
  const params = new URLSearchParams(hash.slice(queryIndex + 1));
  const linked = params.get("linked");
  if (linked && linkedMessages[linked]) return { ok: true, message: linkedMessages[linked] };
  const error = params.get("error");
  if (error) return { ok: false, message: linkErrors[error] || linkErrors.link_failed };
  return null;
}

// memberName is what to call a member: their name, else their GitHub login,
// else their email.
export function memberName(user) {
  return user?.name || user?.github_login || user?.email || "";
}

// memberHandle is the line under a member's name: @login and email, or the
// email alone for someone who signs in with Microsoft only.
export function memberHandle(user) {
  const parts = [];
  if (user?.github_login) parts.push(`@${user.github_login}`);
  if (user?.email) parts.push(user.email);
  return parts.join(" · ");
}

// signInMethods are the account buttons the sign-in page shows, in order.
export function signInMethods(authStatus, invite) {
  const methods = Array.isArray(authStatus?.methods) ? authStatus.methods : [];
  const starts = invite?.start_urls;
  return ["github", "microsoft", "auth0"]
    .filter(method => methods.includes(method))
    .filter(method => !starts || Boolean(starts[method]))
    .map(method => ({ method, label: `Continue with ${providerNames[method]}`, start: starts?.[method] || `/auth/${method}/start` }));
}

// minPasswordLength is the shortest password the control plane takes.
export const minPasswordLength = 12;

// passwordProblem says what is wrong with a new password and its confirmation
// before they are sent, or "" when nothing is. The control plane checks again.
export function passwordProblem(password, confirm) {
  if (!password) return "";
  if ([...password].length < minPasswordLength) return `Use at least ${minPasswordLength} characters.`;
  if (!password.trim()) return "A password cannot be only spaces.";
  if (confirm !== undefined && confirm !== "" && confirm !== password) return "The passwords do not match.";
  return "";
}

// passwordReady is whether a new password may be sent: long enough, and
// confirmed.
export function passwordReady(password, confirm) {
  return Boolean(password) && confirm === password && !passwordProblem(password, confirm);
}

// resetSecret reads the secret of a password reset link, #/reset-password#<secret>.
export function resetSecret(hash) {
  return hash.startsWith("#/reset-password#") ? hash.slice("#/reset-password#".length).trim() : "";
}

// githubTokenLink is where a person makes a GitHub token for their jobs.
export const githubTokenLink = "https://github.com/settings/personal-access-tokens/new";

// azureTokenLink is where a person makes an Azure DevOps token for the
// organization Machinist works in.
export function azureTokenLink(organization) {
  return organization ? `https://dev.azure.com/${encodeURIComponent(organization)}/_usersSettings/tokens` : "https://dev.azure.com/";
}

// smtpPorts are the ports mail servers take submissions on, and how.
export const smtpPorts = [
  [587, "587 (STARTTLS)"],
  [465, "465 (TLS)"],
];
