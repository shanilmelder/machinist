package azdo

import "testing"

func TestTextReadsBoardsHTML(t *testing.T) {
	for source, want := range map[string]string{
		"":      "",
		"plain": "plain",
		"<div>One</div><div>Two&nbsp;&lt;3</div>":    "One\nTwo <3",
		"<p>Steps:</p><ol><li>a</li><li>b</li></ol>": "Steps:\n\n- a\n- b",
		"line<br>break<br/>":                         "line\nbreak",
		"<script>x</script>kept":                     "xkept",
	} {
		if got := Text(source); got != want {
			t.Errorf("Text(%q) = %q, want %q", source, got, want)
		}
	}
}

func TestHTMLWritesTextBoardsShows(t *testing.T) {
	got := HTML("Machinist opened a pull request: https://dev.azure.com/c/p/_git/r/pullrequest/4.\n<b>not bold</b>\n\nNext")
	want := `<p>Machinist opened a pull request: <a href="https://dev.azure.com/c/p/_git/r/pullrequest/4">https://dev.azure.com/c/p/_git/r/pullrequest/4</a>.<br>&lt;b&gt;not bold&lt;/b&gt;</p><p>Next</p>`
	if got != want {
		t.Fatalf("HTML = %s\nwant   %s", got, want)
	}
}
