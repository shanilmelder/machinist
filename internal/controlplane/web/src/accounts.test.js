import assert from "node:assert/strict";
import test from "node:test";
import { accountNotice, azureTokenLink, memberHandle, memberName, passwordProblem, passwordReady, resetSecret, signInMethods } from "./accounts.js";

test("account notices say what linking did", () => {
  assert.deepEqual(accountNotice("#/settings/account?linked=github"), { ok: true, message: "GitHub is linked. You can sign in with it too." });
  assert.equal(accountNotice("#/settings/account?error=account_taken").ok, false);
  assert.match(accountNotice("#/settings/account?error=whatever").message, /could not be linked/);
  assert.equal(accountNotice("#/settings/account"), null);
  assert.equal(accountNotice("#/settings/account?linked=nonsense"), null);
});

test("members are named without a GitHub login", () => {
  assert.equal(memberName({ name: "", github_login: "", email: "ada@contoso.com" }), "ada@contoso.com");
  assert.equal(memberName({ name: "Ada", github_login: "ada" }), "Ada");
  assert.equal(memberHandle({ github_login: "ada", email: "ada@contoso.com" }), "@ada · ada@contoso.com");
  assert.equal(memberHandle({ github_login: "", email: "ada@contoso.com" }), "ada@contoso.com");
});

test("the sign-in page offers each enabled account, and what an invite takes", () => {
  const both = { methods: ["github", "microsoft"] };
  assert.deepEqual(signInMethods(both).map(m => m.start), ["/auth/github/start", "/auth/microsoft/start"]);
  assert.deepEqual(signInMethods({ methods: ["microsoft"] }).map(m => m.label), ["Continue with Microsoft"]);
  // An invite for a GitHub login takes GitHub only.
  assert.deepEqual(signInMethods(both, { start_urls: { github: "/auth/github/start" } }).map(m => m.method), ["github"]);
  assert.deepEqual(signInMethods({}), []);
  assert.deepEqual(signInMethods({ methods: ["auth0"] }).map(m => [m.label, m.start]), [["Continue with Auth0", "/auth/auth0/start"]]);
});

test("Azure DevOps tokens are made in the organization's settings", () => {
  assert.equal(azureTokenLink("shanil melder"), "https://dev.azure.com/shanil%20melder/_usersSettings/tokens");
});

test("a new password is long enough and confirmed before it is sent", () => {
  assert.equal(passwordProblem("", ""), "");
  assert.match(passwordProblem("short", ""), /at least 12/);
  assert.match(passwordProblem("            ", ""), /only spaces/);
  assert.equal(passwordProblem("long enough pass", ""), "", "no complaint until a confirmation is typed");
  assert.match(passwordProblem("long enough pass", "long enough"), /do not match/);
  assert.equal(passwordReady("long enough pass", "long enough pass"), true);
  assert.equal(passwordReady("long enough pass", ""), false);
  assert.equal(passwordReady("short", "short"), false);
  // Characters, not bytes: twelve accented letters are enough.
  assert.equal(passwordReady("ééééééééééé1", "ééééééééééé1"), true);
});

test("a reset link's secret is read from its address alone", () => {
  assert.equal(resetSecret("#/reset-password#mpwr_abc"), "mpwr_abc");
  assert.equal(resetSecret("#/invite#minv_abc"), "");
  assert.equal(resetSecret("#/sign-in"), "");
});