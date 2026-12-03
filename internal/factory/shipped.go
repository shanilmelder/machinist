package factory

import (
	"io/fs"

	machinistexamples "github.com/owainlewis/machinist/examples"
)

// Shipped returns the starter factory embedded in this Machinist binary. A new
// install starts with it.
func Shipped() fs.FS {
	sub, err := fs.Sub(machinistexamples.Files, "factory")
	if err != nil {
		panic(err)
	}
	return sub
}
