import { useCallback, useEffect, useRef, useState } from "react";
import { api, SignedOutError } from "./api.js";
import { projectNames } from "./projects.js";

// useProjects loads the projects. reload fetches them again, such as after one
// is made. A failure is shown; signing out is passed up.
export function useProjects(onSignedOut) {
  const [projects, setProjects] = useState(null);
  const [error, setError] = useState("");
  const [retrying, setRetrying] = useState(false);
  const onSignedOutRef = useRef(onSignedOut);
  onSignedOutRef.current = onSignedOut;
  const seqRef = useRef(0);
  const mountedRef = useRef(true);

  const load = useCallback(async () => {
    const seq = ++seqRef.current;
    try {
      const reply = await api("/api/v1/projects");
      if (!mountedRef.current || seq !== seqRef.current) return;
      setProjects(Array.isArray(reply?.projects) ? reply.projects : []);
      setError("");
    } catch (failure) {
      if (!mountedRef.current || seq !== seqRef.current) return;
      if (failure instanceof SignedOutError) onSignedOutRef.current?.();
      else setError(failure.message);
    }
  }, []);

  useEffect(() => {
    mountedRef.current = true;
    load();
    return () => { mountedRef.current = false; seqRef.current += 1; };
  }, [load]);

  const retry = useCallback(async () => {
    setRetrying(true);
    try { await load(); } finally { if (mountedRef.current) setRetrying(false); }
  }, [load]);

  return { projects, error, retrying, reload: load, retry };
}

// useProjectNames maps project IDs to names, for labelling jobs. It is a nicety:
// until it loads, or if it fails, jobs show their repository instead.
export function useProjectNames(enabled = true) {
  const [names, setNames] = useState(() => new Map());
  useEffect(() => {
    if (!enabled) return undefined;
    let cancelled = false;
    api("/api/v1/projects")
      .then(reply => { if (!cancelled) setNames(projectNames(reply?.projects)); })
      .catch(() => {});
    return () => { cancelled = true; };
  }, [enabled]);
  return names;
}
