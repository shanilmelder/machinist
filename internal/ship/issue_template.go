package ship

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// IssueTemplateFile is the issue template a planner writes each task in, in
// the control directory.
const IssueTemplateFile = "issue-template.md"

// issueTemplateDirectory is where GitHub keeps a repository's issue templates.
const issueTemplateDirectory = ".github/ISSUE_TEMPLATE"

// IssueTemplate is a GitHub issue template: a Markdown template with front
// matter, or a YAML issue form.
type IssueTemplate struct {
	// Path is the template's path in the repository.
	Path string
	// Title starts the title of each issue, such as "[Feature]: ".
	Title     string
	Labels    []string
	Assignees []string
	// Body is the text to fill in: the Markdown template's body, or the
	// form's fields as the "### <label>" sections GitHub files a form as.
	Body string
	// Sections are the headings of Body, which each task's text keeps.
	Sections []string
}

// templateList is a list of labels or assignees, which a template gives as a
// YAML list or as one comma-separated string.
type templateList []string

func (list *templateList) UnmarshalYAML(node *yaml.Node) error {
	var items []string
	switch node.Kind {
	case yaml.ScalarNode:
		items = strings.Split(node.Value, ",")
	case yaml.SequenceNode:
		if err := node.Decode(&items); err != nil {
			return err
		}
	default:
		return fmt.Errorf("line %d: want a list or a comma-separated string", node.Line)
	}
	*list = (*list)[:0]
	for _, item := range items {
		if item = strings.TrimSpace(item); item != "" {
			*list = append(*list, item)
		}
	}
	return nil
}

type templateHeader struct {
	Title     string       `yaml:"title"`
	Labels    templateList `yaml:"labels"`
	Assignees templateList `yaml:"assignees"`
}

type issueForm struct {
	templateHeader `yaml:",inline"`
	Body           []struct {
		Type       string `yaml:"type"`
		Attributes struct {
			Label       string `yaml:"label"`
			Description string `yaml:"description"`
			Placeholder string `yaml:"placeholder"`
			Options     []any  `yaml:"options"`
		} `yaml:"attributes"`
		Validations struct {
			Required bool `yaml:"required"`
		} `yaml:"validations"`
	} `yaml:"body"`
}

var markdownHeading = regexp.MustCompile(`^#{1,6}\s+(.+?)\s*#*\s*$`)

// sharedPromptDirectory is where a run's control directory holds Machinist's
// shared prompts, which can be issue templates too.
const sharedPromptDirectory = "prompts"

// LoadIssueTemplate reads the issue template name. A bare name, such as
// "feature" or "bug_report.yml", is the repository's template of that file
// name in .github/ISSUE_TEMPLATE, with or without its extension, or else
// Machinist's shared prompt prompts/<name>.md in the control directory, so a
// repository's own template wins over the shared one. "prompts/<name>" is only
// the shared prompt, and any other path is a file in the repository checked out
// at repo.
func LoadIssueTemplate(repo, control, name string) (IssueTemplate, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return IssueTemplate{}, errors.New("name an issue template")
	}
	type candidate struct{ root, path string }
	var candidates []candidate
	withExtensions := func(root, base string, extensions ...string) {
		if path.Ext(base) != "" {
			candidates = append(candidates, candidate{root, base})
			return
		}
		for _, extension := range extensions {
			candidates = append(candidates, candidate{root, base + extension})
		}
	}
	shared, isShared := strings.CutPrefix(name, sharedPromptDirectory+"/")
	switch {
	case isShared:
		withExtensions(control, path.Join(sharedPromptDirectory, shared), ".md")
	case !strings.Contains(name, "/"):
		withExtensions(repo, path.Join(issueTemplateDirectory, name), ".md", ".yml", ".yaml")
		withExtensions(control, path.Join(sharedPromptDirectory, name), ".md")
	default:
		candidates = append(candidates, candidate{repo, name})
	}
	for _, candidate := range candidates {
		if !filepath.IsLocal(filepath.FromSlash(candidate.path)) {
			return IssueTemplate{}, fmt.Errorf("issue template %q is outside the repository", name)
		}
		if candidate.root == "" {
			continue
		}
		source, err := os.ReadFile(filepath.Join(candidate.root, filepath.FromSlash(candidate.path)))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return IssueTemplate{}, fmt.Errorf("read issue template %s: %w", candidate.path, err)
		}
		template, err := parseIssueTemplate(candidate.path, string(source))
		if err != nil {
			return IssueTemplate{}, fmt.Errorf("issue template %s: %w", candidate.path, err)
		}
		return template, nil
	}
	message := fmt.Sprintf("there is no issue template %q", name)
	if !isShared && !strings.Contains(name, "/") {
		message += fmt.Sprintf(" in the repository's %s or in Machinist's shared prompts (add it as %s in Settings → Pipelines and agents)",
			issueTemplateDirectory, path.Join(sharedPromptDirectory, strings.TrimSuffix(name, path.Ext(name))+".md"))
	}
	if available := issueTemplates(repo); len(available) > 0 {
		message += "; the repository has " + strings.Join(available, ", ")
	}
	return IssueTemplate{}, errors.New(message)
}

// issueTemplates are the names of the repository's issue templates.
func issueTemplates(repo string) []string {
	entries, _ := os.ReadDir(filepath.Join(repo, filepath.FromSlash(issueTemplateDirectory)))
	var names []string
	for _, entry := range entries {
		extension := path.Ext(entry.Name())
		if entry.Type().IsRegular() && slices.Contains([]string{".md", ".yml", ".yaml"}, extension) && entry.Name() != "config.yml" && entry.Name() != "config.yaml" {
			names = append(names, strings.TrimSuffix(entry.Name(), extension))
		}
	}
	return names
}

func parseIssueTemplate(name, source string) (IssueTemplate, error) {
	source = strings.ReplaceAll(source, "\r\n", "\n")
	var template IssueTemplate
	switch path.Ext(name) {
	case ".yml", ".yaml":
		var form issueForm
		if err := yaml.Unmarshal([]byte(source), &form); err != nil {
			return template, err
		}
		if len(form.Body) == 0 {
			return template, errors.New("the form has no body")
		}
		template = templateFrom(form.templateHeader)
		template.Body = formBody(form)
	default:
		header, body, err := splitFrontMatter(source)
		if err != nil {
			return template, err
		}
		template = templateFrom(header)
		template.Body = strings.TrimSpace(body)
	}
	template.Path = name
	template.Sections = headings(template.Body)
	return template, nil
}

func templateFrom(header templateHeader) IssueTemplate {
	return IssueTemplate{Title: header.Title, Labels: header.Labels, Assignees: header.Assignees}
}

// splitFrontMatter splits a Markdown template into its front matter, between
// "---" lines, and its body.
func splitFrontMatter(source string) (templateHeader, string, error) {
	var header templateHeader
	rest, ok := strings.CutPrefix(source, "---\n")
	if !ok {
		return header, source, nil
	}
	front, body, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		front, ok = strings.CutSuffix(rest, "\n---")
		if !ok {
			return header, "", errors.New(`its front matter has no closing "---" line`)
		}
	}
	if err := yaml.Unmarshal([]byte(front), &header); err != nil {
		return header, "", fmt.Errorf("front matter: %w", err)
	}
	return header, body, nil
}

// formBody is an issue form as GitHub files it: each field a "### <label>"
// section. What the form says of a field is a comment under its heading.
func formBody(form issueForm) string {
	var sections []string
	for _, field := range form.Body {
		attributes := field.Attributes
		if field.Type == "markdown" || attributes.Label == "" {
			continue
		}
		var hints []string
		for _, hint := range []string{attributes.Description, attributes.Placeholder} {
			if hint = strings.TrimSpace(hint); hint != "" {
				hints = append(hints, hint)
			}
		}
		if field.Validations.Required {
			hints = append(hints, "Required.")
		}
		var options []string
		for _, option := range attributes.Options {
			switch option := option.(type) {
			case string:
				options = append(options, option)
			case map[string]any:
				if label, ok := option["label"].(string); ok {
					options = append(options, label)
				}
			}
		}
		var section strings.Builder
		fmt.Fprintf(&section, "### %s\n", attributes.Label)
		if field.Type == "dropdown" && len(options) > 0 {
			hints = append(hints, "One of: "+strings.Join(options, "; ")+".")
		}
		if len(hints) > 0 {
			fmt.Fprintf(&section, "\n<!-- %s -->\n", strings.ReplaceAll(strings.Join(hints, " "), "-->", "->"))
		}
		if field.Type == "checkboxes" {
			section.WriteString("\n")
			for _, option := range options {
				fmt.Fprintf(&section, "- [ ] %s\n", option)
			}
		}
		sections = append(sections, strings.TrimRight(section.String(), "\n"))
	}
	return strings.Join(sections, "\n\n")
}

// headings are the headings of a Markdown text, outside code blocks.
func headings(text string) []string {
	var found []string
	fenced := false
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\n")
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
			continue
		}
		if match := markdownHeading.FindStringSubmatch(line); match != nil && !fenced {
			found = append(found, match[1])
		}
	}
	return found
}

// missingSections are the template's sections a task's text leaves out.
func (template IssueTemplate) missingSections(text string) []string {
	have := map[string]bool{}
	for _, heading := range headings(text) {
		have[strings.ToLower(heading)] = true
	}
	var missing []string
	for _, section := range template.Sections {
		if !have[strings.ToLower(section)] {
			missing = append(missing, section)
		}
	}
	return missing
}

// IssueTitle is a task's title as the template files it.
func (template IssueTemplate) IssueTitle(title string) string {
	if template.Title == "" || strings.HasPrefix(title, template.Title) {
		return title
	}
	return template.Title + title
}

// WriteIssueTemplate writes the body of the issue template name, from the
// repository checked out at repo or the control directory's shared prompts, to
// issue-template.md in the control directory, where a planner reads it to
// write each task in its sections.
func WriteIssueTemplate(repo, control, name string) (IssueTemplate, error) {
	template, err := LoadIssueTemplate(repo, control, name)
	if err != nil {
		return template, err
	}
	if template.Body == "" {
		return template, fmt.Errorf("issue template %s has no body to follow", template.Path)
	}
	if err := os.WriteFile(filepath.Join(control, IssueTemplateFile), []byte(template.Body+"\n"), 0o600); err != nil {
		return template, err
	}
	return template, nil
}
