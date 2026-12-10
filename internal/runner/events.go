package runner

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"
)

const maxRecordedOutputBytes = 64 << 20

const MaxEventLogBytes = 32 << 20

const (
	truncationEventReserve = 1 << 10
	// stepEventReserve sets aside space per step for lifecycle events
	// (step.started, run.started, process.started, run.completed) so a
	// multi-step run that truncates output still fits inside MaxEventLogBytes.
	stepEventReserve = 2 << 10
)

type Event struct {
	Sequence int64     `json:"sequence"`
	Time     time.Time `json:"time"`
	Type     string    `json:"type"`
	Stream   string    `json:"stream,omitempty"`
	Message  string    `json:"message,omitempty"`
	Encoding string    `json:"encoding,omitempty"`
	Data     string    `json:"data,omitempty"`
	// Step names the step that logged the event. Branches of a parallel
	// group log at the same time, so the order of events alone cannot say
	// whose output is whose.
	Step string `json:"step,omitempty"`
	// Group names the group of a branch's events.
	Group string `json:"group,omitempty"`
	// Iteration is the time round of a loop step's events.
	Iteration int `json:"iteration,omitempty"`
}

func (log *eventLog) appendOutput(stream string, data []byte) error {
	log.mu.Lock()
	defer log.mu.Unlock()
	if log.outputTruncated {
		return nil
	}
	remaining := log.outputLimit - log.outputBytes
	recorded := data
	truncated := int64(len(data)) > remaining
	if truncated {
		if remaining > 0 {
			recorded = data[:remaining]
		} else {
			recorded = nil
		}
	}
	if len(recorded) > 0 {
		event := Event{
			Type:     "process.output",
			Stream:   stream,
			Encoding: "base64",
			Data:     base64.StdEncoding.EncodeToString(recorded),
		}
		body, err := log.encodeEvent(event)
		if err != nil {
			return err
		}
		if log.fileBytes+int64(len(body))+log.outputReserve() > log.fileLimit {
			truncated = true
		} else if err := log.writeEncoded(body); err != nil {
			return fmt.Errorf("write event log: %w", err)
		} else {
			log.outputBytes += int64(len(recorded))
		}
	}
	if truncated {
		log.outputTruncated = true
		if err := log.writeEvent(Event{
			Type:    "process.output_truncated",
			Message: fmt.Sprintf("recording stopped after %d output bytes or %d event bytes; live output continues", log.outputLimit, log.fileLimit),
		}); err != nil {
			return fmt.Errorf("write event log: %w", err)
		}
	}
	return nil
}

// eventLog writes a run's events. Every view of one log shares its file and
// limits; forStep gives a view whose events carry a step's name.
type eventLog struct {
	*eventSink
	step, group string
	iteration   int
}

type eventSink struct {
	mu              sync.Mutex
	file            *os.File
	sequence        int64
	outputBytes     int64
	outputLimit     int64
	fileBytes       int64
	fileLimit       int64
	reserveBytes    int64
	outputTruncated bool
}

func newEventLog(path string) (*eventLog, error) {
	return newEventLogForSteps(path, 0)
}

func newEventLogForSteps(path string, steps int) (*eventLog, error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create event log: %w", err)
	}
	reserve := int64(truncationEventReserve)
	if steps > 0 {
		reserve += int64(steps) * stepEventReserve
	}
	return &eventLog{eventSink: &eventSink{
		file:         file,
		outputLimit:  maxRecordedOutputBytes,
		fileLimit:    MaxEventLogBytes,
		reserveBytes: reserve,
	}}, nil
}

// forStep is a view of the log whose events name the step. A branch's view
// keeps naming its group.
func (log *eventLog) forStep(name string) *eventLog {
	if name == log.step {
		return log
	}
	return &eventLog{eventSink: log.eventSink, step: name}
}

// forBranch is a view of the log whose events name a group's branch.
func (log *eventLog) forBranch(group, name string) *eventLog {
	return &eventLog{eventSink: log.eventSink, step: name, group: group}
}

// forIteration is a view of the log whose events name a loop's step and the
// time round.
func (log *eventLog) forIteration(loop, name string, iteration int) *eventLog {
	return &eventLog{eventSink: log.eventSink, step: name, group: loop, iteration: iteration}
}

// append records a lifecycle event. Lifecycle events are never rejected for
// exceeding fileLimit, which bounds recorded process output rather than step
// state transitions.
func (log *eventLog) append(eventType, stream, message string) error {
	log.mu.Lock()
	defer log.mu.Unlock()
	if err := log.writeEvent(Event{
		Type:    eventType,
		Stream:  stream,
		Message: message,
	}); err != nil {
		return fmt.Errorf("write event log: %w", err)
	}
	return nil
}

func (log *eventLog) outputReserve() int64 {
	reserve := log.reserveBytes
	if reserve < truncationEventReserve {
		reserve = truncationEventReserve
	}
	if half := log.fileLimit / 2; reserve > half && half > truncationEventReserve {
		reserve = half
	}
	return reserve
}

func (log *eventLog) writeEvent(event Event) error {
	body, err := log.encodeEvent(event)
	if err != nil {
		return err
	}
	return log.writeEncoded(body)
}

func (log *eventLog) writeEncoded(body []byte) error {
	written, err := log.file.Write(body)
	if err != nil {
		return err
	}
	if written != len(body) {
		return fmt.Errorf("wrote %d of %d bytes", written, len(body))
	}
	log.sequence++
	log.fileBytes += int64(written)
	return nil
}

func (log *eventLog) encodeEvent(event Event) ([]byte, error) {
	event.Sequence = log.sequence + 1
	event.Step, event.Group, event.Iteration = log.step, log.group, log.iteration
	event.Time = time.Now().UTC()
	body, err := json.Marshal(event)
	if err != nil {
		return nil, err
	}
	return append(body, '\n'), nil
}

func (log *eventLog) sync() error {
	log.mu.Lock()
	defer log.mu.Unlock()
	if err := log.file.Sync(); err != nil {
		return fmt.Errorf("sync event log: %w", err)
	}
	return nil
}

func (log *eventLog) close() error {
	log.mu.Lock()
	defer log.mu.Unlock()
	if err := log.file.Sync(); err != nil {
		_ = log.file.Close()
		return fmt.Errorf("sync event log: %w", err)
	}
	if err := log.file.Close(); err != nil {
		return fmt.Errorf("close event log: %w", err)
	}
	return nil
}
