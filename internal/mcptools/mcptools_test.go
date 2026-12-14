package mcptools

import (
	"strings"
	"testing"
)

func TestALongToolDescriptionIsCutOnAWord(t *testing.T) {
	long := strings.Repeat("word ", 200)
	got := shortDescription(long)
	if len(got) > maxDescription+len("…") || !strings.HasSuffix(got, "word…") {
		t.Fatalf("short description = %q", got)
	}
}
