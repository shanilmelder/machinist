package dockerrunner

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/runner"
)

func TestPassPauseMakesThePauseFileOnceTheJobIsPaused(t *testing.T) {
	exchange := t.TempDir()
	var paused atomic.Bool
	stop := passPause(paused.Load, exchange)
	defer stop()

	flag := runner.PauseFlag(exchange)
	time.Sleep(1500 * time.Millisecond)
	if flag() {
		t.Fatal("pause file made before anyone paused the job")
	}
	paused.Store(true)
	deadline := time.Now().Add(5 * time.Second)
	for !flag() {
		if time.Now().After(deadline) {
			t.Fatalf("no %s in %s after the job was paused", runner.PauseFile, exchange)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestPassPauseWithoutAPauseSignalDoesNothing(t *testing.T) {
	exchange := t.TempDir()
	passPause(nil, exchange)()
	if _, err := os.Stat(filepath.Join(exchange, runner.PauseFile)); !os.IsNotExist(err) {
		t.Fatalf("stat pause file = %v, want not exist", err)
	}
}
