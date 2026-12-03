package examples

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	validVerdict  = `{"decision": "approve", "risk": "low", "reason": "Static page only."}`
	brokenVerdict = `{"decision": "approve", "risk": "low", "reason": "Static page only."}` + "\nDone.\n"
)

// runMergeGate runs merge-gate.sh with a stand-in machinist whose judge writes
// verdicts[n] on its nth call, and whose gate reads a verdict the way the real
// one does: one JSON object and nothing more.
func runMergeGate(t *testing.T, verdicts ...string) (control, log string, err error) {
	t.Helper()
	bin, control := t.TempDir(), t.TempDir()
	for i, verdict := range verdicts {
		if err := os.WriteFile(filepath.Join(bin, "verdict"+string(rune('0'+i))), []byte(verdict), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	calls := filepath.Join(bin, "calls")
	machinist := `#!/bin/sh
echo "$*" >> '` + calls + `'
case "$1" in
agent)
  n=$(grep -c '^agent' '` + calls + `')
  cp '` + bin + `'/verdict$((n - 1)) "$MACHINIST_DIR/merge-gate.json" ;;
gate)
  if [ "$(cat "$MACHINIST_DIR/merge-gate.json")" != '` + validVerdict + `' ] && ! grep -q human_review "$MACHINIST_DIR/merge-gate.json"; then
    echo "machinist: merge-gate.json must contain a single JSON object" >&2
    exit 1
  fi
  echo "verdict ok" ;;
esac
`
	git := "#!/bin/sh\necho 1\n"
	for name, body := range map[string]string{"machinist": machinist, "git": git} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	script, err := filepath.Abs(filepath.Join("factory", "scripts", "merge-gate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", script)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "MACHINIST_DIR="+control)
	out, runErr := cmd.CombinedOutput()
	called, _ := os.ReadFile(calls)
	return control, string(out) + "\n[calls]\n" + string(called), runErr
}

func verdictOf(t *testing.T, control string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(control, "merge-gate.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestMergeGateAsksOnceMoreForAnUnreadableVerdict(t *testing.T) {
	// A readable verdict the first time: one judge, then the tripwire.
	control, log, err := runMergeGate(t, validVerdict)
	if err != nil || strings.Count(log, "agent merge-gate") != 1 || !strings.Contains(log, "gate --tripwire") || verdictOf(t, control) != validVerdict {
		t.Fatalf("err = %v\n%s", err, log)
	}

	// Unreadable, then readable: the log shows what it wrote, and the second
	// verdict stands.
	control, log, err = runMergeGate(t, brokenVerdict, validVerdict)
	if err != nil || strings.Count(log, "agent merge-gate") != 2 || verdictOf(t, control) != validVerdict {
		t.Fatalf("err = %v\n%s", err, log)
	}
	for _, want := range []string{"the verdict could not be read: machinist: merge-gate.json must contain a single JSON object", "merge-gate.json held:", "Done.", "asking the judge once more"} {
		if !strings.Contains(log, want) {
			t.Fatalf("log lacks %q:\n%s", want, log)
		}
	}

	// Unreadable twice: the step still succeeds, and leaves the pull request
	// for a person.
	control, log, err = runMergeGate(t, brokenVerdict, brokenVerdict)
	if err != nil || strings.Count(log, "agent merge-gate") != 2 || !strings.Contains(log, "gate --tripwire") {
		t.Fatalf("err = %v\n%s", err, log)
	}
	if got := verdictOf(t, control); !strings.Contains(got, `"decision": "human_review"`) || !strings.Contains(got, `"risk": "high"`) {
		t.Fatalf("verdict = %s", got)
	}
}
