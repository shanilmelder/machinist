import React from "react";
import { GitPullRequestArrow } from "lucide-react";
import { prFix } from "./jobs.js";

// PRFixBadge marks a queued job that goes before the others, because it fixes
// an open pull request. Every other job shows nothing.
export function PRFixBadge({ ticket, state }) {
  const fix = prFix(ticket, state);
  if (!fix) return null;
  return <span className="pr-fix-badge" data-fix={fix.kind} title={fix.title}>
    <GitPullRequestArrow className="size-3" aria-hidden="true" />
    <span>{fix.label}</span>
  </span>;
}
