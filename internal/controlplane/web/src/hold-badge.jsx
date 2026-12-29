import React from "react";
import { CircleAlert } from "lucide-react";

// HoldBadge says why a job's own steps left its pull request for a person,
// such as checks that failed. With no reason it shows nothing.
export function HoldBadge({ reason }) {
  if (!reason) return null;
  return <span className="hold-badge" title={`The pull request waits for a person: ${reason}`}>
    <CircleAlert className="size-3" aria-hidden="true" />
    <span>{reason}</span>
  </span>;
}
