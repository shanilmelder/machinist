package tickets

import (
	"errors"
	"testing"
)

func TestFactoryWritesAreAllOrNothingAndOrdered(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()

	empty, err := store.Factory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if empty.Revision != 0 || empty.Imported || empty.DefaultPipeline != "" || len(empty.Items) != 0 {
		t.Fatalf("a new store's factory = %+v", empty)
	}

	defaultPipeline := "default"
	revision, err := store.WriteFactory(ctx, FactoryWrite{
		Revision: 0,
		Actor:    "import",
		Put: []FactoryItem{
			{Kind: FactoryPipeline, Name: "default", Body: `{"description":"d"}`},
			{Kind: FactoryAgent, Name: "implement", Body: `{"harness":"claude"}`},
			{Kind: FactoryFile, Name: "scripts/checkout.sh", Body: "#!/bin/sh\n"},
		},
		DefaultPipeline: &defaultPipeline,
		Imported:        true,
	})
	if err != nil || revision != 1 {
		t.Fatalf("WriteFactory() = %d, %v", revision, err)
	}
	got, err := store.Factory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != 1 || !got.Imported || got.DefaultPipeline != "default" || len(got.Items) != 3 {
		t.Fatalf("factory = %+v", got)
	}
	if item := got.Items[0]; item.Kind != FactoryAgent || item.Version != 1 || item.UpdatedBy != "import" || item.UpdatedAt.IsZero() {
		t.Fatalf("first item = %+v", item)
	}

	// A write against an old revision changes nothing.
	if _, err := store.WriteFactory(ctx, FactoryWrite{Revision: 0, Delete: []FactoryItem{{Kind: FactoryPipeline, Name: "default"}}}); !errors.Is(err, ErrFactoryChanged) {
		t.Fatalf("a stale write err = %v, want ErrFactoryChanged", err)
	}
	if again, _ := store.Factory(ctx); len(again.Items) != 3 || again.Revision != 1 {
		t.Fatalf("a stale write changed the factory: %+v", again)
	}

	// Saving an item again counts its version; deleting removes it.
	if _, err := store.CreateAutomation(ctx, Automation{Name: "nightly", Repo: "o/r", Preset: "default", Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	renamed := "main"
	revision, err = store.WriteFactory(ctx, FactoryWrite{
		Revision:        1,
		Actor:           "alice",
		Put:             []FactoryItem{{Kind: FactoryPipeline, Name: "main", Body: `{"description":"d"}`}, {Kind: FactoryAgent, Name: "implement", Body: `{"harness":"codex"}`}},
		Delete:          []FactoryItem{{Kind: FactoryPipeline, Name: "default"}},
		DefaultPipeline: &renamed,
		RenamePipelines: map[string]string{"default": "main"},
	})
	if err != nil || revision != 2 {
		t.Fatalf("WriteFactory() = %d, %v", revision, err)
	}
	if current, err := store.FactoryRevision(ctx); err != nil || current != 2 {
		t.Fatalf("FactoryRevision() = %d, %v", current, err)
	}
	got, _ = store.Factory(ctx)
	byName := map[string]FactoryItem{}
	for _, item := range got.Items {
		byName[item.Kind+":"+item.Name] = item
	}
	if _, ok := byName["pipeline:default"]; ok || byName["pipeline:main"].Version != 1 || got.DefaultPipeline != "main" {
		t.Fatalf("after the rename: %+v", got)
	}
	if agent := byName["agent:implement"]; agent.Version != 2 || agent.Body != `{"harness":"codex"}` || agent.UpdatedBy != "alice" {
		t.Fatalf("agent = %+v", agent)
	}
	if automation, err := store.Automation(ctx, "nightly"); err != nil || automation.Pipeline != "main" {
		t.Fatalf("the automation follows the rename: %+v, %v", automation, err)
	}
}
