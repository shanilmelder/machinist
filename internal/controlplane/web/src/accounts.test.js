import assert from "node:assert/strict";
import test from "node:test";
import { accountNotice, azureTokenLink, codeReady, memberHandle, memberName, passwordProblem, passwordReady, recoveryCodesText, resetSecret, signInMethods, twoFactorPending } from "./accounts.js";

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
test("a sign-in that comes back for its code is read from the address", () => {
  assert.equal(twoFactorPending("#/sign-in?two_factor=1"), true);
  assert.equal(twoFactorPending("#/sign-in?error=oauth_failed"), false);
  assert.equal(twoFactorPending("#/sign-in"), false);
  assert.equal(twoFactorPending("#/jobs?two_factor=1"), false);
});

test("a code is sent once it is whole", () => {
  assert.equal(codeReady("123456", false), true);
  assert.equal(codeReady("123 456", false), true);
  assert.equal(codeReady("12345", false), false);
  assert.equal(codeReady("abcdef", false), false);
  assert.equal(codeReady("k7mq-2xhp-9tra", true), true);
  assert.equal(codeReady("k7mq-2xhp", true), false);
});

test("saved recovery codes say which Machinist they are for", () => {
  const text = recoveryCodesText(["aaaa-bbbb-cccc", "dddd-eeee-ffff"], "machinist.example.com");
  assert.match(text, /^Machinist recovery codes for machinist\.example\.com\n/);
  assert.match(text, /\naaaa-bbbb-cccc\ndddd-eeee-ffff\n$/);
});
