package flow

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Limits on what one step may write to $MACHINIST_OUTPUT.
const (
	MaxOutputs          = 32
	MaxOutputValueBytes = 1024
	MaxOutputFileBytes  = 64 << 10
)

// ParseOutputs reads a step's output file: one name=value line per output,
// with the last value for a name winning. Blank lines are ignored. It returns
// nil for a file with no outputs.
func ParseOutputs(body string) (map[string]string, error) {
	if len(body) > MaxOutputFileBytes {
		return nil, fmt.Errorf("the output file is larger than %d KiB", MaxOutputFileBytes>>10)
	}
	if !utf8.ValidString(body) || strings.ContainsRune(body, 0) {
		return nil, fmt.Errorf("the output file must be valid UTF-8 without NUL bytes")
	}
	var outputs map[string]string
	for number, line := range strings.Split(body, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("output line %d: write name=value, not %q", number+1, clip(line))
		}
		name = strings.TrimSpace(name)
		if !ValidOutputName(name) {
			return nil, fmt.Errorf("output line %d: invalid name %q (must match ^[a-z][a-z0-9_]*$)", number+1, clip(name))
		}
		if len(value) > MaxOutputValueBytes {
			return nil, fmt.Errorf("output %s is longer than %d bytes", name, MaxOutputValueBytes)
		}
		if outputs == nil {
			outputs = map[string]string{}
		}
		outputs[name] = value
		if len(outputs) > MaxOutputs {
			return nil, fmt.Errorf("a step may set at most %d outputs", MaxOutputs)
		}
	}
	return outputs, nil
}

func clip(text string) string {
	const most = 40
	if len(text) <= most {
		return text
	}
	cut := most
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}
