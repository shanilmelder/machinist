package ghclient

import "context"

type ownerKey struct{}

// ForOwner marks ctx as work for a job that ownerUserID owns. The client's
// token source reads it, so a call for that job can use the owner's own GitHub
// App. An empty owner leaves ctx as it is.
func ForOwner(ctx context.Context, ownerUserID string) context.Context {
	if ownerUserID == "" {
		return ctx
	}
	return context.WithValue(ctx, ownerKey{}, ownerUserID)
}

// OwnerOf returns the job owner ForOwner put in ctx, or "" for none.
func OwnerOf(ctx context.Context) string {
	owner, _ := ctx.Value(ownerKey{}).(string)
	return owner
}
