package azdo

import (
	"html"
	"regexp"
	"strings"
)

var (
	htmlBreak   = regexp.MustCompile(`(?i)<br\s*/?>|</(p|div|h[1-6]|tr|pre|blockquote)>`)
	htmlItem    = regexp.MustCompile(`(?i)<li[^>]*>`)
	htmlTag     = regexp.MustCompile(`<[^>]*>`)
	blankLines  = regexp.MustCompile(`\n{3,}`)
	spaceRuns   = regexp.MustCompile(`[ \t\f\v\x{00a0}]+`)
	textLink    = regexp.MustCompile(`https?://[^\s<>"]+`)
	linkTrailer = ".,;:!?)]}'"
)

// Text turns the HTML Azure Boards keeps in descriptions and comments into
// plain text, keeping its line breaks and list items.
func Text(source string) string {
	text := htmlItem.ReplaceAllString(source, "\n- ")
	text = htmlBreak.ReplaceAllString(text, "\n")
	text = htmlTag.ReplaceAllString(text, "")
	text = html.UnescapeString(text)
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSpace(spaceRuns.ReplaceAllString(line, " "))
	}
	text = blankLines.ReplaceAllString(strings.Join(lines, "\n"), "\n\n")
	return strings.TrimSpace(text)
}

// HTML writes plain text as the HTML Azure Boards shows: each paragraph its
// own, each line break kept, and each web address a link.
func HTML(text string) string {
	var out strings.Builder
	for _, paragraph := range strings.Split(strings.TrimSpace(text), "\n\n") {
		paragraph = strings.TrimSpace(paragraph)
		if paragraph == "" {
			continue
		}
		lines := strings.Split(paragraph, "\n")
		for i, line := range lines {
			lines[i] = linkify(line)
		}
		out.WriteString("<p>" + strings.Join(lines, "<br>") + "</p>")
	}
	return out.String()
}

// linkify escapes a line of text and makes each web address in it a link.
func linkify(line string) string {
	var out strings.Builder
	last := 0
	for _, match := range textLink.FindAllStringIndex(line, -1) {
		start, end := match[0], match[1]
		for end > start && strings.ContainsRune(linkTrailer, rune(line[end-1])) {
			end--
		}
		address := line[start:end]
		out.WriteString(html.EscapeString(line[last:start]))
		out.WriteString(`<a href="` + html.EscapeString(address) + `">` + html.EscapeString(address) + `</a>`)
		last = end
	}
	out.WriteString(html.EscapeString(line[last:]))
	return out.String()
}
