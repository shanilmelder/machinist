import { test } from "node:test";
import assert from "node:assert/strict";
import { pullRequestURL, repoURL } from "./repos.js";

test("GitHub repositories link to github.com", () => {
  assert.equal(repoURL("owner/repo"), "https://github.com/owner/repo");
  assert.equal(pullRequestURL("owner/repo", 7), "https://github.com/owner/repo/pull/7");
});

test("Azure DevOps repositories link to their _git page", () => {
  assert.equal(repoURL("dev.azure.com/contoso/My Project/api"), "https://dev.azure.com/contoso/My%20Project/_git/api");
  assert.equal(pullRequestURL("dev.azure.com/contoso/My Project/api", 7), "https://dev.azure.com/contoso/My%20Project/_git/api/pullrequest/7");
});

test("no pull request has no link", () => {
  assert.equal(pullRequestURL("owner/repo", 0), "");
  assert.equal(pullRequestURL("", 3), "");
});
