package tickets

import "testing"

func TestRepositoriesAddedInTheAppAreKeptOnceAndCanBeRemoved(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	for _, repo := range []string{"owner/web", "owner/api", "Owner/API"} {
		if err := store.AddRepository(ctx, repo, "owain"); err != nil {
			t.Fatal(err)
		}
	}
	repositories, err := store.Repositories(ctx)
	if err != nil || len(repositories) != 2 || repositories[0].Repo != "owner/api" || repositories[1].Repo != "owner/web" || repositories[0].AddedBy != "owain" || repositories[0].AddedAt.IsZero() {
		t.Fatalf("repositories = %+v, err = %v", repositories, err)
	}
	if removed, err := store.RemoveRepository(ctx, "OWNER/web"); err != nil || !removed {
		t.Fatalf("removed = %v, err = %v", removed, err)
	}
	if removed, err := store.RemoveRepository(ctx, "owner/web"); err != nil || removed {
		t.Fatalf("removed twice = %v, err = %v", removed, err)
	}
	if repositories, _ := store.Repositories(ctx); len(repositories) != 1 {
		t.Fatalf("repositories = %+v", repositories)
	}
}
