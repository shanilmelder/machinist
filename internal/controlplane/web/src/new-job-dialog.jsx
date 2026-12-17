import React, { useCallback, useEffect, useRef, useState } from "react";
import { FolderGit2, LoaderCircle, Play } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { ErrorBanner } from "@/components/ui/error-banner";
import { Select } from "@/components/ui/select";
import { api, SignedOutError } from "./api.js";
import { onlineHarnessSet } from "./automations.js";
import { branchPreview, canStart, harnessOptionLabel, hasOnlineRunner, initialInputValues, initialPipeline, jobKinds, keyFor, modelPlaceholder, pipelineInputs, runRequest, supportedHarnesses, titleOf } from "./new-job.js";
import { jobHref } from "./routes.js";
import { AgentBadges } from "./agent-badge.jsx";
import { HarnessMark } from "./harness-mark.jsx";
import { pipelineAgents } from "./agents.js";
import { jobTeamChoice } from "./teams.js";
import { loadTeamChoice, TeamField, TeamWarning } from "./team-field.jsx";

function NewJobSkeleton() {
  return <div className="modal-body new-job-skeleton" role="status" aria-busy="true">
    <span className="sr-only">Loading pipelines</span>
    <div aria-hidden="true">
      <span className="skeleton skeleton-label skeleton-field-label" style={{ width: "76px" }} />
      <span className="skeleton skeleton-control" />
    </div>
    <div aria-hidden="true">
      <span className="skeleton skeleton-label skeleton-field-label" style={{ width: "48px" }} />
      <span className="skeleton skeleton-control" />
      <div className="preset-about">
        <span className="skeleton skeleton-text" style={{ width: "62%" }} />
        <div className="preset-steps">
          <span className="skeleton skeleton-pill" style={{ width: "74px" }} />
          <span className="skeleton skeleton-pill" style={{ width: "88px" }} />
          <span className="skeleton skeleton-pill" style={{ width: "68px" }} />
        </div>
      </div>
    </div>
    <div className="new-job-fields-row" aria-hidden="true">
      <div>
        <span className="skeleton skeleton-label skeleton-field-label" style={{ width: "110px" }} />
        <span className="skeleton skeleton-control" />
      </div>
      <div>
        <span className="skeleton skeleton-label skeleton-field-label" style={{ width: "96px" }} />
        <span className="skeleton skeleton-control" />
      </div>
    </div>
    <div aria-hidden="true">
      <span className="skeleton skeleton-label skeleton-field-label" style={{ width: "54px" }} />
      <span className="skeleton skeleton-textarea" />
      <span className="skeleton skeleton-meta" style={{ width: "210px", marginTop: "6px" }} />
    </div>
    <div className="modal-foot" aria-hidden="true">
      <span className="skeleton skeleton-meta" style={{ width: "96px" }} />
      <span className="skeleton skeleton-button" style={{ width: "108px", height: "36px" }} />
    </div>
  </div>;
}

// NewJobDialog starts a job in a project through the run API, like curl or a
// tracker would. The job works on the project's repository, and once it
// starts its page opens.
export function NewJobDialog({ project, onClose, onSignedOut }) {
  const [options, setOptions] = useState(null);
  const [pipeline, setPipeline] = useState("");
  const repo = project.repo;
  const [baseBranch, setBaseBranch] = useState("");
  const [kind, setKind] = useState("feature");
  const [inputs, setInputs] = useState({});
  const [harness, setHarness] = useState("");
  const [model, setModel] = useState("");
  const [team, setTeam] = useState("");
  const [prompt, setPrompt] = useState("");
  const [loadError, setLoadError] = useState("");
  const [retrying, setRetrying] = useState(false);
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);
  const lastKey = useRef(null);
  const loadSeq = useRef(0);
  const mounted = useRef(true);
  const promptRef = useRef(null);
  useEffect(() => () => { mounted.current = false; }, []);
  // The prompt is what needs writing, so it has focus once the form is there.
  const loaded = Boolean(options);
  useEffect(() => { if (loaded) promptRef.current?.focus(); }, [loaded]);

  const loadOptions = useCallback(async () => {
    const seq = ++loadSeq.current;
    const loadRunners = api("/api/v1/runners")
      .then(reply => ({ loaded: true, runners: Array.isArray(reply?.runners) ? reply.runners : [] }))
      .catch(failure => {
        if (failure instanceof SignedOutError) throw failure;
        return { loaded: false, runners: [] };
      });
    try {
      const [pipelinesRes, runners, teamChoice] = await Promise.all([api("/api/v1/pipelines"), loadRunners, loadTeamChoice()]);
      if (!mounted.current || seq !== loadSeq.current) return;
      const pipelineList = pipelinesRes.pipelines || pipelinesRes.presets || [];
      const firstPipeline = initialPipeline(pipelineList, pipelinesRes.default);
      const firstPipelineObj = pipelineList.find(item => item.name === firstPipeline);
      setOptions({
        pipelines: pipelineList,
        runners: runners.runners,
        runnersLoaded: runners.loaded,
        teamChoice,
      });
      setTeam(teamChoice.initial);
      setPipeline(firstPipeline);
      setInputs(initialInputValues(firstPipelineObj));
      setLoadError("");
    } catch (failure) {
      if (!mounted.current || seq !== loadSeq.current) return;
      if (failure instanceof SignedOutError) onSignedOut();
      else setLoadError(failure.message);
    }
  }, [onSignedOut]);

  useEffect(() => {
    loadOptions();
    return () => { loadSeq.current += 1; };
  }, [loadOptions]);

  const retryLoad = useCallback(async () => {
    setRetrying(true);
    try {
      await loadOptions();
    } finally {
      if (mounted.current) setRetrying(false);
    }
  }, [loadOptions]);

  const chosen = options?.pipelines.find(item => item.name === pipeline);
  const declaredInputs = pipelineInputs(chosen);
  const onlineHarnesses = onlineHarnessSet(options?.runners);

  function changePipeline(next) {
    setPipeline(next);
    const nextPipelineObj = options?.pipelines.find(item => item.name === next);
    setInputs(initialInputValues(nextPipelineObj));
  }

  function changeHarness(next) {
    setHarness(next);
    if (next !== harness) setModel("");
  }

  const teamChoice = options?.teamChoice || jobTeamChoice(null);
  const ready = canStart({ pipeline, repo, prompt, inputs, pipelineInputs: declaredInputs }) && !teamChoice.none && !pending;
  async function submit(event) {
    event.preventDefault();
    if (!ready) return;
    setPending(true);
    setError("");
    const fields = declaredInputs.length > 0 ? { project: project.id, pipeline, prompt, inputs } : { project: project.id, pipeline, prompt };
    if (baseBranch.trim()) fields.base_branch = baseBranch.trim();
    if (harness.trim()) fields.harness = harness.trim();
    if (model.trim()) fields.model = model.trim();
    if (kind === "bug") fields.kind = kind;
    if (team) fields.team = team;
    lastKey.current = keyFor(lastKey.current, fields);
    try {
      const job = await api("/machinist/run", {
        method: "POST",
        body: runRequest({ key: lastKey.current.key, project: project.id, pipeline, baseBranch, prompt, inputs, pipelineInputs: declaredInputs, harness, model, kind, team }),
      });
      if (mounted.current) window.location.hash = jobHref(job.id);
    } catch (failure) {
      if (!mounted.current) return;
      if (failure instanceof SignedOutError) onSignedOut();
      else setError(failure.message);
      setPending(false);
    }
  }
  function submitOnShortcut(event) {
    if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) submit(event);
  }

  const title = titleOf(prompt);
  return <Dialog
    id="new-job-title"
    title={`New job in ${project.name}`}
    meta={<><FolderGit2 className="size-3.5" aria-hidden="true" />{repo}</>}
    busy={pending}
    wide
    onClose={onClose}
  >
    {!options && !loadError && <NewJobSkeleton />}
    {!options && loadError && <div className="modal-body"><ErrorBanner message={loadError} onRetry={retryLoad} retrying={retrying} /></div>}
    {options && <form className="modal-body new-job" onSubmit={submit}>
      {options.runnersLoaded && !hasOnlineRunner(options.runners) && (
        <p className="page-warning" role="status">
          No runners are online. You can still start a job, and it will wait in the queue until a runner connects.{" "}
          <a href="#/runners">View Runners</a>
        </p>
      )}
      <TeamWarning choice={teamChoice} />
      <div>
        <label className="field-label" htmlFor="new-job-prompt">Prompt</label>
        <textarea ref={promptRef} id="new-job-prompt" className="field-control new-job-prompt" rows={8} value={prompt} onChange={event => setPrompt(event.target.value)} onKeyDown={submitOnShortcut} placeholder="What should the agent do? Paste a spec or describe the change." disabled={pending} />
        <p className="field-hint">{title ? <>Title: <strong>{title}</strong></> : "The first line becomes the job's title."}</p>
      </div>
      <TeamField id="new-job-team" choice={teamChoice} value={team} onChange={setTeam} disabled={pending} />
      <div>
        <label className="field-label" htmlFor="new-job-pipeline">Pipeline</label>
        <Select id="new-job-pipeline" value={pipeline} onChange={changePipeline} disabled={pending} aria-describedby="new-job-pipeline-about">
          {options.pipelines.map(item => <option key={item.name} value={item.name}>{item.name}</option>)}
        </Select>
        {chosen && <div id="new-job-pipeline-about" className="preset-about">
          {chosen.description && <p>{chosen.description}</p>}
          <ol className="preset-steps" aria-label="Steps">{chosen.steps.map(step => <li key={step.name}><span>{step.name}{step.agents.map((agent, index) => <HarnessMark key={index} harness={agent.harness} className="preset-step-mark" />)}</span></li>)}</ol>
          {pipelineAgents(chosen).length > 0 && <p className="preset-agents"><span className="preset-agents-label">Agents</span><AgentBadges agents={pipelineAgents(chosen)} /></p>}
        </div>}
      </div>
      {declaredInputs.length > 0 && <fieldset className="preset-inputs">
        <legend className="field-label">Pipeline inputs</legend>
        <div className="preset-inputs-grid">
          {declaredInputs.map(item => <div key={item.name} className="preset-input-field">
            <label className="field-label" htmlFor={`new-job-input-${item.name}`}>
              <code>{item.name}</code>
              {item.required ? <span className="field-required" aria-label="required">*</span> : <span className="field-optional">(optional)</span>}
            </label>
            <input
              id={`new-job-input-${item.name}`}
              className="field-control"
              value={inputs[item.name] ?? ""}
              onChange={event => setInputs(current => ({ ...current, [item.name]: event.target.value }))}
              onKeyDown={submitOnShortcut}
              placeholder={item.default !== undefined ? item.default : ""}
              required={item.required}
              disabled={pending}
            />
            {item.description && <p className="field-hint">{item.description}</p>}
          </div>)}
        </div>
      </fieldset>}
      <div className="new-job-fields-row">
        <div>
          <label className="field-label" htmlFor="new-job-harness">Harness <span className="field-optional">(optional)</span></label>
          <Select id="new-job-harness" value={harness} onChange={changeHarness} disabled={pending}>
            <option value="">Pipeline default</option>
            {supportedHarnesses.map(item => <option key={item} value={item}>{harnessOptionLabel(item, onlineHarnesses)}</option>)}
          </Select>
        </div>
        <div>
          <label className="field-label" htmlFor="new-job-model">Model <span className="field-optional">(optional)</span></label>
          <input
            id="new-job-model"
            className="field-control"
            value={model}
            onChange={event => setModel(event.target.value)}
            placeholder={modelPlaceholder(harness)}
            disabled={pending}
          />
        </div>
      </div>
      <div className="new-job-fields-row">
        <div>
          <label className="field-label" htmlFor="new-job-kind">Type</label>
          <Select id="new-job-kind" value={kind} onChange={setKind} disabled={pending} aria-describedby="new-job-branch">
            {jobKinds.map(([value, label]) => <option key={value} value={value}>{label}</option>)}
          </Select>
          <p id="new-job-branch" className="field-hint">Branch: <code>{branchPreview(kind, title)}</code></p>
        </div>
        <div>
          <label className="field-label" htmlFor="new-job-base-branch">Base branch <span className="field-optional">(optional)</span></label>
          <input
            id="new-job-base-branch"
            className="field-control"
            value={baseBranch}
            onChange={event => setBaseBranch(event.target.value)}
            onKeyDown={submitOnShortcut}
            placeholder="Repository default branch"
            disabled={pending}
          />
        </div>
      </div>
      {error && <ErrorBanner message={error} />}
      <footer className="modal-foot">
        <span className="field-hint new-job-shortcut">Ctrl or ⌘ + Enter to start</span>
        <div className="modal-foot-actions">
          <Button type="button" variant="outline" onClick={onClose} disabled={pending}>Cancel</Button>
          <Button type="submit" disabled={!ready} aria-busy={pending || undefined}>
            {pending ? <LoaderCircle className="size-4 state-working" aria-hidden="true" /> : <Play className="size-4" aria-hidden="true" />}
            {pending ? "Starting" : "Start job"}
          </Button>
        </div>
      </footer>
    </form>}
  </Dialog>;
}
