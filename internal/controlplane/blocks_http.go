package controlplane

import (
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/tickets"
)

// blockView is a block as the web app lists and edits it.
type blockView struct {
	Name string            `json:"name"`
	Spec factory.BlockSpec `json:"spec"`
	factoryRecord
	UsedBy []string `json:"used_by"`
}

type blockRequest struct {
	Name    string            `json:"name"`
	Version int64             `json:"version"`
	Spec    factory.BlockSpec `json:"spec"`
}

func (s *Server) listBlocks(w http.ResponseWriter, r *http.Request, _ string) {
	blocks := []blockView{}
	if stored, ok := s.storedForView(r.Context()); ok {
		for _, name := range slices.Sorted(maps.Keys(stored.source.Blocks)) {
			blocks = append(blocks, blockView{
				Name:          name,
				Spec:          stored.source.Blocks[name],
				factoryRecord: recordOf(stored.items[factoryKey{tickets.FactoryBlock, name}]),
				UsedBy:        orEmpty(blockUses(name, stored.source)),
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"blocks": blocks})
}

func (s *Server) createBlock(w http.ResponseWriter, r *http.Request, tokenName string) {
	var request blockRequest
	if !decodeJSON(w, r, maxFactoryRequestBytes, &request) {
		return
	}
	name := strings.TrimSpace(request.Name)
	s.saveFactory(w, r, tokenName, "block.created", name, http.StatusCreated, func(draft *factoryDraft, _ config.Config) error {
		if _, exists := draft.source.Blocks[name]; exists {
			return refuse(http.StatusConflict, "there is already a block named %s", name)
		}
		return draft.putBlock(name, request.Spec)
	})
}

// updateBlock saves a block. A new name renames it, and the steps that use
// it follow.
func (s *Server) updateBlock(w http.ResponseWriter, r *http.Request, tokenName string) {
	old := r.PathValue("name")
	var request blockRequest
	if !decodeJSON(w, r, maxFactoryRequestBytes, &request) {
		return
	}
	name := strings.TrimSpace(request.Name)
	if name == "" {
		name = old
	}
	action := "block.updated"
	if name != old {
		action = "block.renamed"
	}
	s.saveFactory(w, r, tokenName, action, name, http.StatusOK, func(draft *factoryDraft, _ config.Config) error {
		if err := checkVersion(draft, factoryKey{tickets.FactoryBlock, old}, request.Version, "block "+old); err != nil {
			return err
		}
		if name != old {
			if _, exists := draft.source.Blocks[name]; exists {
				return refuse(http.StatusConflict, "there is already a block named %s", name)
			}
			if err := draft.renameBlock(old, name); err != nil {
				return err
			}
		}
		return draft.putBlock(name, request.Spec)
	})
}

func (s *Server) deleteBlock(w http.ResponseWriter, r *http.Request, tokenName string) {
	name := r.PathValue("name")
	s.saveFactory(w, r, tokenName, "block.deleted", name, http.StatusNoContent, func(draft *factoryDraft, _ config.Config) error {
		if _, ok := draft.source.Blocks[name]; !ok {
			return refuse(http.StatusNotFound, "block %s is not found", name)
		}
		if uses := blockUses(name, draft.source); len(uses) > 0 {
			return usedBy("block "+name, uses)
		}
		draft.deleteBlock(name)
		return nil
	})
}
