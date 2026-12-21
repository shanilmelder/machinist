package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"

	"github.com/owainlewis/machinist/internal/flow"
	"github.com/owainlewis/machinist/internal/harness"
	"github.com/owainlewis/machinist/internal/protocol"
)

// The files a command step finds through MACHINIST_OUTPUT, MACHINIST_STOP,
// MACHINIST_ASK and MACHINIST_WAIT_ON. They are cleared before each step, so a
// step reads and writes only its own.
const (
	stepOutputFile = "step-output.env"
	stepStopFile   = "step-stop.md"
	stepAskFile    = "step-ask.md"
	stepWaitOnFile = "step-wait-on.txt"
)

// stepFlow is what a run's conditions read: the outcome and outputs of each
// step so far, and the job's inputs. It is kept in protocol.StepsFile in the
// control directory, so steps can read it and a checkpoint carries it to the
// run that resumes.
type stepFlow struct {
	path  string
	state flow.State
}

func newStepFlow(control string, inputs map[string]string) *stepFlow {
	return &stepFlow{
		path:  filepath.Join(control, protocol.StepsFile),
		state: flow.State{Steps: map[string]flow.StepState{}, Inputs: maps.Clone(inputs)},
	}
}

// load reads the steps a checkpoint restored. A missing file means none ran.
func (f *stepFlow) load() error {
	body, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var saved struct {
		Steps map[string]flow.StepState `json:"steps"`
	}
	if err := json.Unmarshal(body, &saved); err != nil {
		return fmt.Errorf("read %s: %w", protocol.StepsFile, err)
	}
	maps.Copy(f.state.Steps, saved.Steps)
	return nil
}

// record keeps a step's outcome and outputs, and writes them out.
func (f *stepFlow) record(name, outcome string, outputs map[string]string) error {
	f.state.Steps[name] = flow.StepState{Outcome: outcome, Outputs: outputs}
	body, err := json.Marshal(struct {
		Steps map[string]flow.StepState `json:"steps"`
	}{f.state.Steps})
	if err != nil {
		return err
	}
	return os.WriteFile(f.path, body, 0o600)
}

// allows reports whether a step's condition holds. A step with none always
// runs. The control plane checked the condition when the pipeline was saved,
// so an error here means the request was changed or is from a newer version.
func (f *stepFlow) allows(step Step) (bool, error) {
	if step.If == "" {
		return true, nil
	}
	condition, err := flow.Parse(step.If)
	if err != nil {
		return false, fmt.Errorf("condition %q: %w", step.If, err)
	}
	return condition.Eval(f.state), nil
}

// clearStepFiles removes what the previous step left in MACHINIST_OUTPUT,
// MACHINIST_STOP, MACHINIST_ASK, MACHINIST_WAIT_ON and its usage file.
func clearStepFiles(control string) error {
	for _, name := range []string{stepOutputFile, stepStopFile, stepAskFile, stepWaitOnFile, harness.UsageFile} {
		if err := os.Remove(filepath.Join(control, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// stepOutputs reads what the step wrote to MACHINIST_OUTPUT.
func stepOutputs(control string) (map[string]string, error) {
	path := filepath.Join(control, stepOutputFile)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("MACHINIST_OUTPUT is not a regular file")
	}
	if info.Size() > flow.MaxOutputFileBytes {
		return nil, fmt.Errorf("MACHINIST_OUTPUT is larger than %d KiB", flow.MaxOutputFileBytes>>10)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return flow.ParseOutputs(string(body))
}

// stepStop is the reason the step wrote to MACHINIST_STOP, or empty.
func stepStop(control string) (string, error) {
	return readControlFile(control, stepStopFile)
}

// stepAsk is what the step asked a person in MACHINIST_ASK, or empty.
func stepAsk(control string) (string, error) {
	return readControlFile(control, stepAskFile)
}

// stepWaitOn is the issues or work items the step's question waits on, from
// MACHINIST_WAIT_ON, or none.
func stepWaitOn(control string) ([]int, error) {
	text, err := readControlFile(control, stepWaitOnFile)
	if err != nil {
		return nil, err
	}
	return protocol.ParseWaitsOn(text), nil
}
