package controlplane

import (
	"archive/zip"
	"bytes"
	"embed"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"text/template"
)

// The files of a Docker runner, ready to fill in. The Runners page shows them
// and offers them as a ZIP, so both always say the same.
//
//go:embed runnersample/*.tmpl
var runnerSampleFiles embed.FS

var runnerSampleTemplates = template.Must(template.ParseFS(runnerSampleFiles, "runnersample/*.tmpl"))

// runnerSampleNames are the sample's files, in the order the page shows them.
var runnerSampleNames = []struct{ name, template string }{
	{".env.example", "env.example.tmpl"},
	{"compose.yaml", "compose.yaml.tmpl"},
	{"runner.yaml", "runner.yaml.tmpl"},
	{"README.md", "README.md.tmpl"},
}

// runnerSampleAgent is one way a runner's agents sign in to their provider.
type runnerSampleAgent struct {
	Harness  string
	Variable string
	// About describes the variable in .env.example, and How says where its
	// value comes from in the README.
	About string
	How   string
}

const defaultRunnerSampleAgent = "claude"

// runnerSampleAgents are the sign-ins the sample can be made for, by the name
// ?agent= takes.
var runnerSampleAgents = map[string]runnerSampleAgent{
	"claude": {
		Harness:  "claude",
		Variable: "CLAUDE_CODE_OAUTH_TOKEN",
		About:    "Your Claude subscription. Run `claude setup-token` and paste what it prints.",
		How:      "run `claude setup-token` on any machine with Claude Code, sign in, and copy the token it prints. It uses your own Claude subscription, so keep it to your own work.",
	},
	"anthropic": {
		Harness:  "claude",
		Variable: "ANTHROPIC_API_KEY",
		About:    "An Anthropic API key, from the Claude Console.",
		How:      "an Anthropic API key, from the Claude Console. Its owner is billed for every job.",
	},
	"openai": {
		Harness:  "codex",
		Variable: "OPENAI_API_KEY",
		About:    "An OpenAI API key, for Codex.",
		How:      "an OpenAI API key, for Codex. Its owner is billed for every job.",
	},
}

// Stand-ins for the images when server.runner_image does not name them.
const (
	placeholderImages      = "registry.example.com/machinist/"
	placeholderJobImage    = placeholderImages + "runner:VERSION"
	placeholderRunnerImage = placeholderImages + "runner-docker:VERSION"
)

// RunnerSample is the files that set up a Docker runner.
type RunnerSample struct {
	// ControlPlane is the address the runner dials.
	ControlPlane string `json:"control_plane"`
	// JobImage runs the jobs of projects that name no image.
	JobImage string `json:"job_image"`
	// ImagesKnown is false when server.runner_image does not say where the
	// images are, so the files hold stand-ins for someone to replace.
	ImagesKnown bool `json:"images_known"`
	// DataDirectory holds the runner's work, at the same path on the machine
	// and in the runner's container.
	DataDirectory string `json:"data_directory"`
	// Variable is the one in .env that signs the agents in.
	Variable string             `json:"variable"`
	Files    []RunnerSampleFile `json:"files"`
}

// RunnerSampleFile is one file of a RunnerSample.
type RunnerSampleFile struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

// newRunnerSample fills in the sample's files. image is server.runner_image,
// already tagged. name is the runner's, or empty when it is not known.
func newRunnerSample(controlPlane, image, name string, agent runnerSampleAgent) (RunnerSample, error) {
	runnerImage, jobImage := dockerRunnerImages(image)
	known := runnerImage != ""
	allowed := ""
	if known {
		if slash := strings.LastIndex(jobImage, "/"); slash >= 0 {
			allowed = jobImage[:slash+1] + "*"
		}
	} else {
		runnerImage, jobImage = placeholderRunnerImage, placeholderJobImage
	}
	project := runnerProject(name)
	data := "/var/lib/" + project
	sample := RunnerSample{ControlPlane: controlPlane, JobImage: jobImage, ImagesKnown: known, DataDirectory: data, Variable: agent.Variable}
	for _, file := range runnerSampleNames {
		var body bytes.Buffer
		err := runnerSampleTemplates.ExecuteTemplate(&body, file.template, struct {
			Project, DataDirectory                             string
			ControlPlane, RunnerImage, JobImage, AllowedImages string
			ImagesKnown                                        bool
			Agent                                              runnerSampleAgent
		}{project, data, controlPlane, runnerImage, jobImage, allowed, known, agent})
		if err != nil {
			return RunnerSample{}, fmt.Errorf("write the sample's %s: %w", file.name, err)
		}
		sample.Files = append(sample.Files, RunnerSampleFile{Name: file.name, Content: body.String()})
	}
	return sample, nil
}

// runnerProject names a runner's Compose project and data directory after the
// runner, so that two on one machine don't replace each other. Compose allows
// only lowercase letters, digits, dashes and underscores.
func runnerProject(name string) string {
	if name == "" {
		return "machinist-runner"
	}
	return "machinist-runner-" + strings.ReplaceAll(strings.ToLower(name), ".", "-")
}

// zip packs the sample's files.
func (sample RunnerSample) zip() ([]byte, error) {
	var body bytes.Buffer
	archive := zip.NewWriter(&body)
	for _, file := range sample.Files {
		entry, err := archive.Create(file.Name)
		if err != nil {
			return nil, err
		}
		if _, err := entry.Write([]byte(file.Content)); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return body.Bytes(), nil
}

// runnerSample builds the sample a request asks for, or answers with why not.
func (s *Server) runnerSample(w http.ResponseWriter, r *http.Request) (RunnerSample, bool) {
	query := r.URL.Query()
	signIn := query.Get("agent")
	if signIn == "" {
		signIn = defaultRunnerSampleAgent
	}
	agent, ok := runnerSampleAgents[signIn]
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Errorf("unknown agent %q: use claude, anthropic or openai", signIn))
		return RunnerSample{}, false
	}
	name := query.Get("name")
	if name != "" && !runnerNamePattern.MatchString(name) {
		writeError(w, http.StatusBadRequest, errors.New("name must be a runner's name"))
		return RunnerSample{}, false
	}
	sample, err := newRunnerSample(s.controlPlaneURL(r), runnerImage(s.state().config.Server.RunnerImage, s.version), name, agent)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return RunnerSample{}, false
	}
	return sample, true
}

func (s *Server) getRunnerSample(w http.ResponseWriter, r *http.Request, _ string) {
	if sample, ok := s.runnerSample(w, r); ok {
		writeJSON(w, http.StatusOK, sample)
	}
}

// downloadRunnerSample sends the sample as a ZIP. It never holds a token: the
// person puts theirs in .env.
func (s *Server) downloadRunnerSample(w http.ResponseWriter, r *http.Request, _ string) {
	sample, ok := s.runnerSample(w, r)
	if !ok {
		return
	}
	body, err := sample.zip()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="machinist-runner.zip"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// releaseVersion is a published version, such as 0.1.18 or v1.2.3, which the
// runner image is tagged with. A development build has no such tag.
var releaseVersion = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+$`)

// splitImage cuts an image reference before its tag or digest.
func splitImage(image string) (repository, version string) {
	if at := strings.Index(image, "@"); at >= 0 {
		return image[:at], image[at:]
	}
	if colon := strings.LastIndex(image, ":"); colon > strings.LastIndex(image, "/") {
		return image[:colon], image[colon:]
	}
	return image, ""
}

// runnerImage is image tagged with the control plane's version, so a new
// runner matches it, unless image names its own tag or digest.
func runnerImage(image, version string) string {
	if _, tagged := splitImage(image); image == "" || tagged != "" || !releaseVersion.MatchString(version) {
		return image
	}
	return image + ":" + version
}

// runnerImageName is a published runner image's name: the plain runner, or the
// one for a language or for a Docker runner.
var runnerImageName = regexp.MustCompile(`^(.*runner)(-(?:node|python|go|dotnet|docker))?$`)

// dockerRunnerImages works out, from server.runner_image, the image a Docker
// runner itself runs in and the one its jobs run in by default. They are
// published side by side with the same tag: .../runner-docker and .../runner.
// Both are empty when image does not say, as with a digest, which names one
// image alone.
func dockerRunnerImages(image string) (runner, job string) {
	repository, version := splitImage(image)
	name := runnerImageName.FindStringSubmatch(repository)
	if name == nil || strings.HasPrefix(version, "@") {
		return "", ""
	}
	job = image
	if name[2] == "-docker" {
		job = name[1] + version
	}
	return name[1] + "-docker" + version, job
}
