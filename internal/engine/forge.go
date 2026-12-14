package engine

import (
	"errors"

	"github.com/owainlewis/machinist/internal/forge"
	"github.com/owainlewis/machinist/internal/ghclient"
)

// hostClass is how the engine reads a failed call to a code host. A
// forge.Router gives each error the class its own host chose. An error handed
// to the engine some other way, as a test or a caller without a Router does,
// is read as GitHub's, the host Machinist has always reached.
func hostClass(err error) forge.Class {
	var failure *forge.Failure
	if errors.As(err, &failure) {
		return failure.Class
	}
	return ghclient.Forge{}.Classify(err)
}
