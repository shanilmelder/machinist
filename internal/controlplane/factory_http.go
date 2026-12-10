package controlplane

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/tickets"
)

// maxFactoryRequestBytes bounds a request that saves a pipeline, agent,
// script or prompt. A script or prompt may be up to 1 MiB.
const maxFactoryRequestBytes = 2 << 20

// factoryRecord is when, and by whom, a pipeline, agent, script or prompt was
// last saved. An editor sends the version back, so a save on top of someone
// else's is refused.
type factoryRecord struct {
	Version   int64      `json:"version"`
	UpdatedBy string     `json:"updated_by,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

func recordOf(item tickets.FactoryItem) factoryRecord {
	record := factoryRecord{Version: item.Version, UpdatedBy: item.UpdatedBy}
	if !item.UpdatedAt.IsZero() {
		at := item.UpdatedAt
		record.UpdatedAt = &at
	}
	return record
}

// pipelineDefinition is a pipeline as it is edited, beside the resolved view
// of it that /api/v1/pipelines has always given.
type pipelineDefinition struct {
	Spec factory.PipelineSpec `json:"spec"`
	factoryRecord
	UsedBy []string `json:"used_by"`
}

// factoryFileView is a script, shared prompt or MCP server. An MCP server
// has its Discovery: the tools a runner found on it.
type factoryFileView struct {
	Path string `json:"path"`
	Body string `json:"body"`
	factoryRecord
	UsedBy    []string          `json:"used_by"`
	Discovery *mcpDiscoveryView `json:"discovery,omitempty"`
}

// storedForView reads the factory from the database for a listing, or reports
// that there is none to read.
func (s *Server) storedForView(ctx context.Context) (storedFactory, bool) {
	if s.store == nil {
		return storedFactory{}, false
	}
	stored, err := readStoredFactory(ctx, s.store)
	if err != nil || !stored.imported {
		return storedFactory{}, false
	}
	return stored, true
}

func (s *Server) pipelineDefinitions(ctx context.Context) map[string]pipelineDefinition {
	stored, ok := s.storedForView(ctx)
	if !ok {
		return nil
	}
	automations, _ := s.store.Automations(ctx)
	config := s.state().config
	definitions := make(map[string]pipelineDefinition, len(stored.source.Pipelines))
	for name, spec := range stored.source.Pipelines {
		definitions[name] = pipelineDefinition{
			Spec:          spec,
			factoryRecord: recordOf(stored.items[factoryKey{tickets.FactoryPipeline, name}]),
			UsedBy:        orEmpty(pipelineUses(name, stored.source, stored.defaultPipeline, automations, config)),
		}
	}
	return definitions
}

func orEmpty(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

func (s *Server) listFactoryFiles(w http.ResponseWriter, r *http.Request, _ string) {
	files := []factoryFileView{}
	if stored, ok := s.storedForView(r.Context()); ok {
		discoveries := s.mcpDiscoveryViews(r, stored.source.Files)
		for _, path := range slices.Sorted(maps.Keys(stored.source.Files)) {
			files = append(files, factoryFileView{
				Path:          path,
				Body:          stored.source.Files[path],
				factoryRecord: recordOf(stored.items[factoryKey{tickets.FactoryFile, path}]),
				UsedBy:        orEmpty(fileUses(path, stored.source)),
				Discovery:     discoveries[path],
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}

// writeFactoryError answers a refused or failed change to the factory.
func writeFactoryError(w http.ResponseWriter, err error) {
	var refused factoryError
	if errors.As(err, &refused) {
		writeError(w, refused.status, refused.err)
		return
	}
	writeError(w, http.StatusInternalServerError, err)
}

// checkVersion refuses a save made on top of a version someone else replaced.
func checkVersion(draft *factoryDraft, key factoryKey, version int64, label string) error {
	item, ok := draft.stored.items[key]
	if !ok {
		return refuse(http.StatusNotFound, "%s is not found", label)
	}
	if version != 0 && item.Version != version {
		who := item.UpdatedBy
		if who == "" {
			who = "someone else"
		}
		return refuse(http.StatusConflict, "%s was changed by %s since you opened it; reload to see their change", label, who)
	}
	return nil
}

func usedBy(label string, uses []string) error {
	return refuse(http.StatusConflict, "%s is in use: %s", label, strings.Join(uses, "; "))
}

type pipelineRequest struct {
	Name    string               `json:"name"`
	Version int64                `json:"version"`
	Spec    factory.PipelineSpec `json:"spec"`
}

func (s *Server) saveFactory(w http.ResponseWriter, r *http.Request, tokenName, action, target string, status int, change func(*factoryDraft, config.Config) error) {
	actorID, actorName := s.actorInfo(r, tokenName)
	if err := s.changeFactory(r.Context(), actorName, change); err != nil {
		s.audit(r, action, actorID, actorName, target, "failed", slog.String("reason", err.Error()))
		writeFactoryError(w, err)
		return
	}
	s.audit(r, action, actorID, actorName, target, "succeeded")
	if status == http.StatusNoContent {
		w.WriteHeader(status)
		return
	}
	writeJSON(w, status, map[string]string{"name": target})
}

func (s *Server) createPipeline(w http.ResponseWriter, r *http.Request, tokenName string) {
	var request pipelineRequest
	if !decodeJSON(w, r, maxFactoryRequestBytes, &request) {
		return
	}
	name := strings.TrimSpace(request.Name)
	s.saveFactory(w, r, tokenName, "pipeline.created", name, http.StatusCreated, func(draft *factoryDraft, _ config.Config) error {
		if _, exists := draft.source.Pipelines[name]; exists {
			return refuse(http.StatusConflict, "there is already a pipeline named %s", name)
		}
		return draft.putPipeline(name, request.Spec)
	})
}

func (s *Server) updatePipeline(w http.ResponseWriter, r *http.Request, tokenName string) {
	old := r.PathValue("name")
	var request pipelineRequest
	if !decodeJSON(w, r, maxFactoryRequestBytes, &request) {
		return
	}
	name := strings.TrimSpace(request.Name)
	if name == "" {
		name = old
	}
	action := "pipeline.updated"
	if name != old {
		action = "pipeline.renamed"
	}
	s.saveFactory(w, r, tokenName, action, name, http.StatusOK, func(draft *factoryDraft, machinistConfig config.Config) error {
		if err := checkVersion(draft, factoryKey{tickets.FactoryPipeline, old}, request.Version, "pipeline "+old); err != nil {
			return err
		}
		if name != old {
			if _, exists := draft.source.Pipelines[name]; exists {
				return refuse(http.StatusConflict, "there is already a pipeline named %s", name)
			}
			if uses := configPipelineUses(old, machinistConfig); len(uses) > 0 {
				return refuse(http.StatusConflict, "pipeline %s is named by %s; change it there before renaming the pipeline", old, strings.Join(uses, " and "))
			}
			if err := draft.renamePipeline(old, name); err != nil {
				return err
			}
		}
		return draft.putPipeline(name, request.Spec)
	})
}

func (s *Server) deletePipeline(w http.ResponseWriter, r *http.Request, tokenName string) {
	name := r.PathValue("name")
	s.saveFactory(w, r, tokenName, "pipeline.deleted", name, http.StatusNoContent, func(draft *factoryDraft, machinistConfig config.Config) error {
		if _, ok := draft.source.Pipelines[name]; !ok {
			return refuse(http.StatusNotFound, "pipeline %s is not found", name)
		}
		automations, err := s.store.Automations(r.Context())
		if err != nil {
			return err
		}
		if uses := pipelineUses(name, draft.source, draft.defaultPipeline, automations, machinistConfig); len(uses) > 0 {
			return usedBy("pipeline "+name, uses)
		}
		draft.deletePipeline(name)
		return nil
	})
}

func (s *Server) setDefaultPipeline(w http.ResponseWriter, r *http.Request, tokenName string) {
	var request struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, 4<<10, &request) {
		return
	}
	name := strings.TrimSpace(request.Name)
	s.saveFactory(w, r, tokenName, "pipeline.default_set", name, http.StatusOK, func(draft *factoryDraft, _ config.Config) error {
		if _, ok := draft.source.Pipelines[name]; !ok {
			return refuse(http.StatusNotFound, "pipeline %s is not found", name)
		}
		draft.setDefault(name)
		return nil
	})
}

type agentRequest struct {
	Name    string `json:"name"`
	Version int64  `json:"version"`
	factory.AgentSpec
}

func (s *Server) createAgent(w http.ResponseWriter, r *http.Request, tokenName string) {
	var request agentRequest
	if !decodeJSON(w, r, maxFactoryRequestBytes, &request) {
		return
	}
	name := strings.TrimSpace(request.Name)
	s.saveFactory(w, r, tokenName, "agent.created", name, http.StatusCreated, func(draft *factoryDraft, _ config.Config) error {
		if _, exists := draft.source.Agents[name]; exists {
			return refuse(http.StatusConflict, "there is already an agent named %s", name)
		}
		return draft.putAgent(name, request.AgentSpec)
	})
}

func (s *Server) updateAgent(w http.ResponseWriter, r *http.Request, tokenName string) {
	old := r.PathValue("name")
	var request agentRequest
	if !decodeJSON(w, r, maxFactoryRequestBytes, &request) {
		return
	}
	name := strings.TrimSpace(request.Name)
	if name == "" {
		name = old
	}
	action := "agent.updated"
	if name != old {
		action = "agent.renamed"
	}
	s.saveFactory(w, r, tokenName, action, name, http.StatusOK, func(draft *factoryDraft, _ config.Config) error {
		if err := checkVersion(draft, factoryKey{tickets.FactoryAgent, old}, request.Version, "agent "+old); err != nil {
			return err
		}
		if name != old {
			if _, exists := draft.source.Agents[name]; exists {
				return refuse(http.StatusConflict, "there is already an agent named %s", name)
			}
			if _, mentions := agentUses(old, draft.source); len(mentions) > 0 {
				return refuse(http.StatusConflict, "agent %s is run by name from %s; change those to the new name after renaming it, or rename it there first", old, strings.Join(mentions, "; "))
			}
			if err := draft.renameAgent(old, name); err != nil {
				return err
			}
		}
		return draft.putAgent(name, request.AgentSpec)
	})
}

func (s *Server) deleteAgent(w http.ResponseWriter, r *http.Request, tokenName string) {
	name := r.PathValue("name")
	s.saveFactory(w, r, tokenName, "agent.deleted", name, http.StatusNoContent, func(draft *factoryDraft, _ config.Config) error {
		if _, ok := draft.source.Agents[name]; !ok {
			return refuse(http.StatusNotFound, "agent %s is not found", name)
		}
		if steps, mentions := agentUses(name, draft.source); len(steps)+len(mentions) > 0 {
			return usedBy("agent "+name, append(steps, mentions...))
		}
		draft.deleteAgent(name)
		return nil
	})
}

type factoryFileRequest struct {
	Path    string `json:"path"`
	Version int64  `json:"version"`
	Body    string `json:"body"`
}

func (s *Server) createFactoryFile(w http.ResponseWriter, r *http.Request, tokenName string) {
	var request factoryFileRequest
	if !decodeJSON(w, r, maxFactoryRequestBytes, &request) {
		return
	}
	path := strings.TrimSpace(request.Path)
	s.saveFactory(w, r, tokenName, "factory_file.created", path, http.StatusCreated, func(draft *factoryDraft, _ config.Config) error {
		if _, exists := draft.source.Files[path]; exists {
			return refuse(http.StatusConflict, "there is already a file named %s", path)
		}
		draft.putFile(path, request.Body)
		return nil
	})
}

func (s *Server) updateFactoryFile(w http.ResponseWriter, r *http.Request, tokenName string) {
	old := r.PathValue("path")
	var request factoryFileRequest
	if !decodeJSON(w, r, maxFactoryRequestBytes, &request) {
		return
	}
	path := strings.TrimSpace(request.Path)
	if path == "" {
		path = old
	}
	s.saveFactory(w, r, tokenName, "factory_file.updated", path, http.StatusOK, func(draft *factoryDraft, _ config.Config) error {
		if err := checkVersion(draft, factoryKey{tickets.FactoryFile, old}, request.Version, old); err != nil {
			return err
		}
		if path != old {
			if _, exists := draft.source.Files[path]; exists {
				return refuse(http.StatusConflict, "there is already a file named %s", path)
			}
			if uses := fileUses(old, draft.source); len(uses) > 0 {
				return refuse(http.StatusConflict, "%s is named by %s; change those before renaming it", old, strings.Join(uses, "; "))
			}
			draft.deleteFile(old)
		}
		draft.putFile(path, request.Body)
		return nil
	})
}

func (s *Server) deleteFactoryFile(w http.ResponseWriter, r *http.Request, tokenName string) {
	path := r.PathValue("path")
	s.saveFactory(w, r, tokenName, "factory_file.deleted", path, http.StatusNoContent, func(draft *factoryDraft, _ config.Config) error {
		if _, ok := draft.source.Files[path]; !ok {
			return refuse(http.StatusNotFound, "%s is not found", path)
		}
		if uses := fileUses(path, draft.source); len(uses) > 0 {
			return usedBy(path, uses)
		}
		draft.deleteFile(path)
		return nil
	})
}

// pipelineVersionView is one kept version of a pipeline. Spec is set when one
// version is asked for.
type pipelineVersionView struct {
	factoryRecord
	Spec *factory.PipelineSpec `json:"spec,omitempty"`
}

// listPipelineVersions lists the kept versions of a pipeline, newest first.
func (s *Server) listPipelineVersions(w http.ResponseWriter, r *http.Request, _ string) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("there is no database"))
		return
	}
	name := r.PathValue("name")
	versions, err := s.store.FactoryVersions(r.Context(), tickets.FactoryPipeline, name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if len(versions) == 0 {
		writeError(w, http.StatusNotFound, fmt.Errorf("pipeline %s is not found", name))
		return
	}
	views := make([]pipelineVersionView, len(versions))
	for index, version := range versions {
		views[index] = pipelineVersionView{factoryRecord: recordOf(version)}
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": views})
}

// getPipelineVersion reads one kept version of a pipeline, to compare with or
// restore. Restoring is saving it again, as any edit is.
func (s *Server) getPipelineVersion(w http.ResponseWriter, r *http.Request, _ string) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("there is no database"))
		return
	}
	name := r.PathValue("name")
	number, err := strconv.ParseInt(r.PathValue("version"), 10, 64)
	if err != nil || number < 1 {
		writeError(w, http.StatusBadRequest, errors.New("a version is a whole number from 1"))
		return
	}
	version, err := s.store.FactoryVersion(r.Context(), tickets.FactoryPipeline, name, number)
	if errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusNotFound, fmt.Errorf("pipeline %s has no version %d", name, number))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	spec, err := factory.ParsePipelineSpec(name, version.Body)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, pipelineVersionView{factoryRecord: recordOf(version), Spec: &spec})
}
