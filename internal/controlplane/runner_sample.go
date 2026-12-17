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

// Where the publish-image workflow puts the runner images. The sample uses them
// unless server.runner_image names others.
const (
	publishedImages      = "nexus.shanilmelder.com/machinist/"
	publishedRunnerImage = publishedImages + "runner"
)

// RunnerSample is the files that set up a Docker runner.
type RunnerSample struct {
	// ControlPlane is the address the runner dials.
	ControlPlane string `json:"control_plane"`
	// JobImage runs the jobs of projects that name no image.
	JobImage string `json:"job_image"`
	// Registry is the host to sign in to for the runner's image, or empty when
	// the image names none.
	Registry string `json:"registry"`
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
// which may be empty, and version the control plane's. name is the runner's, or
// empty when it is not known.
func newRunnerSample(controlPlane, image, version, name string, agent runnerSampleAgent) (RunnerSample, error) {
	runnerImage, jobImage := dockerRunnerImages(image, version)
	// Jobs may use every image beside the default one, or the published ones
	// when that is an image only this machine has.
	allowed := publishedImages + "*"
	if slash := strings.LastIndex(jobImage, "/"); slash >= 0 {
		allowed = jobImage[:slash+1] + "*"
	}
	registry := imageRegistry(runnerImage)
	project := runnerProject(name)
	data := "/var/lib/" + project
	sample := RunnerSample{ControlPlane: controlPlane, JobImage: jobImage, Registry: registry, DataDirectory: data, Variable: agent.Variable}
	for _, file := range runnerSampleNames {
		var body bytes.Buffer
		err := runnerSampleTemplates.ExecuteTemplate(&body, file.template, struct {
			Project, DataDirectory                             string
			ControlPlane, RunnerImage, JobImage, AllowedImages string
			Registry                                           string
			Agent                                              runnerSampleAgent
		}{project, data, controlPlane, runnerImage, jobImage, allowed, registry, agent})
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
	sample, err := newRunnerSample(s.controlPlaneURL(r), s.state().config.Server.RunnerImage, s.version, name, agent)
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

// imageRegistry is the host an image names, or empty when it names none. As in
// Docker, the first part is a host only if it has a dot or a port, or is
// localhost.
func imageRegistry(image string) string {
	host, _, found := strings.Cut(image, "/")
	if !found || (!strings.ContainsAny(host, ".:") && host != "localhost") {
		return ""
	}
	return host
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
// When image names one image alone, as a digest does, jobs run in that and the
// runner in the published runner-docker. An empty image means the published ones.
func dockerRunnerImages(image, version string) (runner, job string) {
	published := publishedTag(version)
	if image == "" {
		return publishedRunnerImage + "-docker" + published, publishedRunnerImage + published
	}
	image = runnerImage(image, version)
	repository, tag := splitImage(image)
	name := runnerImageName.FindStringSubmatch(repository)
	if name == nil || strings.HasPrefix(tag, "@") {
		return publishedRunnerImage + "-docker" + published, image
	}
	job = image
	if name[2] == "-docker" {
		job = name[1] + tag
	}
	return name[1] + "-docker" + tag, job
}

// publishedVersion is a version the publish-image workflow gives every image,
// the control plane's included. Releases of the binary alone start with a v.
var publishedVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// publishedTag is the tag of the published images that match the control plane,
// or the latest when it is a build that was not published with them.
func publishedTag(version string) string {
	if publishedVersion.MatchString(version) {
		return ":" + version
	}
	return ":latest"
}
