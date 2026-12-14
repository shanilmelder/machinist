import assert from "node:assert/strict";
import test from "node:test";
import { accountNotice, azureTokenLink, memberHandle, memberName, signInMethods } from "./accounts.js";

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
