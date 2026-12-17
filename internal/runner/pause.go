package runner

import (
	"os"
	"path/filepath"
)

// PauseFile is the file a runner makes in a sandboxed run's exchange
// directory when someone pauses the job. The run inside sees it and stops
// before its next step.
const PauseFile = "pause"

// PauseFlag says whether directory holds PauseFile. A sandbox sets it as its
// request's PauseRequested.
func PauseFlag(directory string) func() bool {
	path := filepath.Join(directory, PauseFile)
	return func() bool {
		_, err := os.Stat(path)
		return err == nil
	}
}
