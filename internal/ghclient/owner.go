package ghclient

import (
	"context"

	"github.com/owainlewis/machinist/internal/forge"
)

// ForOwner marks ctx as work for a job that ownerUserID owns. The client's
// token source reads it, so a call for that job can use the owner's own GitHub
// App. An empty owner leaves ctx as it is. It is forge.ForOwner, which code
// that is not about GitHub alone should call.
func ForOwner(ctx context.Context, ownerUserID string) context.Context {
	return forge.ForOwner(ctx, ownerUserID)
}

// OwnerOf returns the job owner ForOwner put in ctx, or "" for none.
func OwnerOf(ctx context.Context) string { return forge.OwnerOf(ctx) }
