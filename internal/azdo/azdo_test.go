package azdo

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/forge"
)

const repository = "dev.azure.com/contoso/My Project/api"

// repoAPI is the escaped path of the test repository's Git API.
const repoAPI = "/contoso/My%20Project/_apis/git/repositories/api"

// fakeAzure answers Azure DevOps REST calls from a table of handlers keyed by
// "METHOD path", and remembers every request.
type fakeAzure struct {
	t        *testing.T
	mu       sync.Mutex
	handlers map[string]http.HandlerFunc
	requests []recorded
}

type recorded struct {
	method, path, query, auth string
	body                      map[string]any
}

func newFake(t *testing.T) (*fakeAzure, *Client) {
	t.Helper()
	fake := &fakeAzure{t: t, handlers: map[string]http.HandlerFunc{}}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	client := &Client{BaseURL: server.URL, Credentials: PAT("pat-secret"), HTTP: server.Client()}
	return fake, client
}

func (f *fakeAzure) on(method, path string, handler http.HandlerFunc) {
	f.handlers[method+" "+path] = handler
}

func (f *fakeAzure) reply(method, path string, status int, body any) {
	f.on(method, path, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	})
}

func (f *fakeAzure) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	data, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(data, &body)
	f.mu.Lock()
	f.requests = append(f.requests, recorded{method: r.Method, path: r.URL.EscapedPath(), query: r.URL.RawQuery, auth: r.Header.Get("Authorization"), body: body})
	handler, ok := f.handlers[r.Method+" "+r.URL.EscapedPath()]
	f.mu.Unlock()
	if !ok {
		f.t.Errorf("unexpected %s %s", r.Method, r.URL.EscapedPath())
		http.Error(w, `{"message":"not faked"}`, http.StatusNotFound)
		return
	}
	handler(w, r)
}

func (f *fakeAzure) last() recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[len(f.requests)-1]
}

func TestClientSignsWithBasicForAPATAndAsksForAPIVersion(t *testing.T) {
	fake, client := newFake(t)
	fake.reply("GET", repoAPI, 200, map[string]any{"id": "r1", "name": "api", "defaultBranch": "refs/heads/main"})
	repo, _ := forge.ParseRepo(repository)
	found, err := client.Repository(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if found.DefaultBranch != "refs/heads/main" {
		t.Fatalf("repository = %+v", found)
	}
	request := fake.last()
	if request.auth != "Basic OnBhdC1zZWNyZXQ=" {
		t.Errorf("Authorization = %q, want Basic of :pat-secret", request.auth)
	}
	if !strings.Contains(request.query, "api-version=7.1") {
		t.Errorf("query = %q", request.query)
	}
}

func TestAuthorizationTellsAccessTokensFromPATs(t *testing.T) {
	if got := Authorization("eyJhbGciOi.eyJzdWIiOi.c2lnbmF0dXJl"); got != "Bearer eyJhbGciOi.eyJzdWIiOi.c2lnbmF0dXJl" {
		t.Errorf("access token header = %q", got)
	}
	if got := Authorization("abc123"); !strings.HasPrefix(got, "Basic ") {
		t.Errorf("PAT header = %q", got)
	}
}

func TestServicePrincipalCachesItsTokenButGivesRunsAFreshOne(t *testing.T) {
	var calls int
	var form []string
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		calls++
		form = append(form, r.URL.Path+" "+r.Form.Get("grant_type")+" "+r.Form.Get("scope")+" "+r.Form.Get("client_secret"))
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "eyJ" + strings.Repeat("a", calls) + ".b.c", "expires_in": 3600})
	}))
	t.Cleanup(login.Close)
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	principal := &ServicePrincipal{TenantID: "tenant", ClientID: "client", ClientSecret: "secret", LoginURL: login.URL, HTTP: login.Client(), now: func() time.Time { return now }}
	first, err := principal.Authorization(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := principal.Authorization(t.Context()); again != first || calls != 1 {
		t.Fatalf("second header = %q after %d sign-ins, want the cached %q", again, calls, first)
	}
	if run, _ := principal.RunToken(t.Context()); calls != 2 || "Bearer "+run == first {
		t.Fatalf("run token %q after %d sign-ins, want a fresh one", run, calls)
	}
	now = now.Add(56 * time.Minute)
	if renewed, _ := principal.Authorization(t.Context()); renewed == first || calls != 3 {
		t.Fatalf("header near expiry = %q after %d sign-ins, want a renewed one", renewed, calls)
	}
	if form[0] != "/tenant/oauth2/v2.0/token client_credentials "+Scope+" secret" {
		t.Fatalf("sign-in = %q", form[0])
	}
}

func TestServicePrincipalSaysWhyEntraRefused(t *testing.T) {
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_client", "error_description": "AADSTS7000215: Invalid client secret provided.\r\nTrace ID: x"})
	}))
	t.Cleanup(login.Close)
	principal := &ServicePrincipal{TenantID: "t", ClientID: "c", ClientSecret: "wrong", LoginURL: login.URL, HTTP: login.Client()}
	_, err := principal.Authorization(t.Context())
	if err == nil || !strings.Contains(err.Error(), "AADSTS7000215: Invalid client secret provided.") || strings.Contains(err.Error(), "Trace ID") {
		t.Fatalf("err = %v", err)
	}
	if !Classify(err).Transient {
		t.Fatal("a sign-in failure should be retried, as GitHub's are")
	}
}

func TestClassifyReadsAzureDevOpsAnswers(t *testing.T) {
	for status, want := range map[int]forge.Class{
		203: {Transient: true},
		401: {Transient: true},
		403: {Permanent: true},
		404: {Permanent: true, NotFound: true},
		409: {Permanent: true},
		429: {RateLimit: true, Transient: true},
		500: {Transient: true},
		503: {Transient: true},
	} {
		if got := Classify(&Error{Operation: "x", Status: status}); got != want {
			t.Errorf("HTTP %d = %+v, want %+v", status, got, want)
		}
	}
	if !Classify(context.DeadlineExceeded).Transient {
		t.Error("a timeout should be transient")
	}
	if Classify(errors.New("something else")) != (forge.Class{}) {
		t.Error("an unknown error should have no class")
	}
}

func TestAnErrorCarriesAzureDevOpsMessageAndRetryAfter(t *testing.T) {
	fake, client := newFake(t)
	fake.on("GET", repoAPI, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"message":"TF400733: The request has been throttled."}`))
	})
	repo, _ := forge.ParseRepo(repository)
	_, err := client.Repository(t.Context(), repo)
	var failure *Error
	if !errors.As(err, &failure) || failure.RetryAfter != 30*time.Second || !strings.Contains(err.Error(), "TF400733") {
		t.Fatalf("err = %v", err)
	}
}

func TestASignInPageIsAnAuthenticationFailure(t *testing.T) {
	fake, client := newFake(t)
	fake.on("GET", repoAPI, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNonAuthoritativeInfo)
		_, _ = w.Write([]byte("<html>Sign in</html>"))
	})
	repo, _ := forge.ParseRepo(repository)
	_, err := client.Repository(t.Context(), repo)
	if err == nil || !strings.Contains(err.Error(), "did not accept the credentials") {
		t.Fatalf("err = %v", err)
	}
}

func pr(id int, status string, extra map[string]any) map[string]any {
	body := map[string]any{
		"pullRequestId":         id,
		"status":                status,
		"creationDate":          "2026-12-14T09:00:00.1234567Z",
		"closedDate":            "0001-01-01T00:00:00",
		"mergeStatus":           "succeeded",
		"lastMergeSourceCommit": map[string]any{"commitId": "head-sha"},
		"repository":            map[string]any{"project": map[string]any{"id": "project-guid"}},
	}
	for key, value := range extra {
		body[key] = value
	}
	return body
}

func TestFindPRPrefersTheOpenPullRequestAndSkipsForks(t *testing.T) {
	fake, client := newFake(t)
	fake.reply("GET", repoAPI+"/pullrequests", 200, map[string]any{"value": []any{
		pr(9, "active", map[string]any{"forkSource": map[string]any{"name": "fork"}}),
		pr(7, "completed", map[string]any{"closedDate": "2026-12-14T10:00:00Z", "lastMergeCommit": map[string]any{"commitId": "merge-sha"}}),
		pr(8, "active", nil),
	}})
	host := &Forge{Client: client}
	found, err := host.FindPR(t.Context(), repository, "feature/x")
	if err != nil {
		t.Fatal(err)
	}
	if found.Number != 8 || found.Merged || found.Closed || found.OpenedAt.IsZero() || !found.ChangedAt.IsZero() {
		t.Fatalf("found = %+v, want open #8", found)
	}
	if query := fake.last().query; !strings.Contains(query, "searchCriteria.sourceRefName=refs%2Fheads%2Ffeature%2Fx") || !strings.Contains(query, "searchCriteria.status=all") {
		t.Fatalf("query = %s", query)
	}
}

func TestFindPRReportsAMergedPullRequest(t *testing.T) {
	fake, client := newFake(t)
	fake.reply("GET", repoAPI+"/pullrequests", 200, map[string]any{"value": []any{
		pr(7, "completed", map[string]any{"closedDate": "2026-12-14T10:00:00Z", "lastMergeCommit": map[string]any{"commitId": "merge-sha"}}),
	}})
	found, err := (&Forge{Client: client}).FindPR(t.Context(), repository, "b")
	if err != nil {
		t.Fatal(err)
	}
	if !found.Merged || found.MergeSHA != "merge-sha" || found.ChangedAt.Format(time.RFC3339) != "2026-12-14T10:00:00Z" {
		t.Fatalf("found = %+v", found)
	}
}

func TestFindPRWithNoPullRequestIsNil(t *testing.T) {
	fake, client := newFake(t)
	fake.reply("GET", repoAPI+"/pullrequests", 200, map[string]any{"value": []any{}})
	found, err := (&Forge{Client: client}).FindPR(t.Context(), repository, "b")
	if err != nil || found != nil {
		t.Fatalf("found = %+v, err = %v", found, err)
	}
}

func TestPullRequestMapsStatesTheWatcherKnows(t *testing.T) {
	for _, test := range []struct{ status, merge, state, mergeState string }{
		{"active", "succeeded", "OPEN", "CLEAN"},
		{"active", "conflicts", "OPEN", "DIRTY"},
		{"active", "queued", "OPEN", "UNKNOWN"},
		{"active", "rejectedByPolicy", "OPEN", "BLOCKED"},
		{"completed", "succeeded", "MERGED", "CLEAN"},
		{"abandoned", "notSet", "CLOSED", "UNKNOWN"},
	} {
		fake, client := newFake(t)
		fake.reply("GET", repoAPI+"/pullrequests/5", 200, pr(5, test.status, map[string]any{"mergeStatus": test.merge}))
		got, err := (&Forge{Client: client}).PullRequest(t.Context(), repository, 5)
		if err != nil {
			t.Fatal(err)
		}
		want := forge.PullRequest{Number: 5, URL: "https://dev.azure.com/contoso/My%20Project/_git/api/pullrequest/5", State: test.state, MergeStateStatus: test.mergeState, HeadRefOid: "head-sha"}
		if got != want {
			t.Errorf("%s/%s = %+v, want %+v", test.status, test.merge, got, want)
		}
	}
}

func TestChecksAreBuildAndStatusPolicies(t *testing.T) {
	fake, client := newFake(t)
	fake.reply("GET", repoAPI+"/pullrequests/5", 200, pr(5, "active", nil))
	evaluation := func(status, kind, name string, buildID int, enabled bool) map[string]any {
		return map[string]any{
			"status": status,
			"configuration": map[string]any{
				"isEnabled": enabled, "isBlocking": true,
				"type":     map[string]any{"id": kind, "displayName": "Build"},
				"settings": map[string]any{"displayName": name},
			},
			"context": map[string]any{"buildId": buildID},
		}
	}
	fake.reply("GET", "/contoso/My%20Project/_apis/policy/evaluations", 200, map[string]any{"value": []any{
		evaluation("approved", buildPolicy, "CI", 41, true),
		evaluation("rejected", buildPolicy, "Lint", 42, true),
		evaluation("running", statusPolicy, "SonarCloud", 0, true),
		evaluation("notApplicable", buildPolicy, "Docs", 0, true),
		evaluation("queued", buildPolicy, "Disabled", 0, false),
		evaluation("queued", "fa4e907d-c16b-4a4c-9dfa-4906e5d171dd", "Minimum reviewers", 0, true),
	}})
	checks, err := (&Forge{Client: client}).Checks(t.Context(), repository, 5)
	if err != nil {
		t.Fatal(err)
	}
	want := []forge.Check{
		{Name: "CI", Bucket: "pass", Link: "https://dev.azure.com/contoso/My%20Project/_build/results?buildId=41"},
		{Name: "Lint", Bucket: "fail", Link: "https://dev.azure.com/contoso/My%20Project/_build/results?buildId=42"},
		{Name: "SonarCloud", Bucket: "pending"},
		{Name: "Docs", Bucket: "skipping"},
	}
	if len(checks) != len(want) {
		t.Fatalf("checks = %+v", checks)
	}
	for i := range want {
		if checks[i] != want[i] {
			t.Errorf("check %d = %+v, want %+v", i, checks[i], want[i])
		}
	}
	if query := fake.last().query; !strings.Contains(query, "artifactId=vstfs%3A%2F%2F%2FCodeReview%2FCodeReviewId%2Fproject-guid%2F5") || !strings.Contains(query, "api-version=7.1-preview.1") {
		t.Errorf("query = %s", query)
	}
}

func noSleep(context.Context, time.Duration) error { return nil }

func TestMergeCompletesAtTheReviewedHeadAndWaitsForTheMergeCommit(t *testing.T) {
	fake, client := newFake(t)
	fake.reply("PATCH", repoAPI+"/pullrequests/5", 200, pr(5, "active", map[string]any{"mergeStatus": "queued"}))
	reads := 0
	fake.on("GET", repoAPI+"/pullrequests/5", func(w http.ResponseWriter, _ *http.Request) {
		reads++
		body := pr(5, "active", map[string]any{"mergeStatus": "queued"})
		if reads == 2 {
			body = pr(5, "completed", map[string]any{"lastMergeCommit": map[string]any{"commitId": "merge-sha"}})
		}
		_ = json.NewEncoder(w).Encode(body)
	})
	host := &Forge{Client: client, MergeStrategy: MergeRebase, sleep: noSleep}
	sha, err := host.Merge(t.Context(), repository, 5, "head-sha")
	if err != nil || sha != "merge-sha" {
		t.Fatalf("sha = %q, err = %v", sha, err)
	}
	var patch recorded
	for _, request := range fake.requests {
		if request.method == "PATCH" {
			patch = request
		}
	}
	if patch.body["status"] != "completed" || patch.body["lastMergeSourceCommit"].(map[string]any)["commitId"] != "head-sha" {
		t.Fatalf("PATCH body = %v", patch.body)
	}
	if options := patch.body["completionOptions"].(map[string]any); options["mergeStrategy"] != "rebase" || options["bypassPolicy"] != false || options["deleteSourceBranch"] != false {
		t.Fatalf("completion options = %v", options)
	}
}

func TestMergeStillCompletingIsTransient(t *testing.T) {
	fake, client := newFake(t)
	fake.reply("PATCH", repoAPI+"/pullrequests/5", 200, pr(5, "active", map[string]any{"mergeStatus": "queued"}))
	fake.reply("GET", repoAPI+"/pullrequests/5", 200, pr(5, "active", map[string]any{"mergeStatus": "queued"}))
	_, err := (&Forge{Client: client, sleep: noSleep}).Merge(t.Context(), repository, 5, "head-sha")
	var transient *forge.TransientError
	if !errors.As(err, &transient) {
		t.Fatalf("err = %T %v, want a TransientError", err, err)
	}
}

func TestMergeRefusalIsAzureDevOpsOwnWords(t *testing.T) {
	fake, client := newFake(t)
	fake.reply("PATCH", repoAPI+"/pullrequests/5", 409, map[string]any{"message": "TF401181: The pull request cannot be completed because it has policies that have not been met."})
	_, err := (&Forge{Client: client}).Merge(t.Context(), repository, 5, "head-sha")
	var transient *forge.TransientError
	if err == nil || errors.As(err, &transient) || err.Error() != "TF401181: The pull request cannot be completed because it has policies that have not been met." {
		t.Fatalf("err = %v", err)
	}
}

func TestMergeReportsAPolicyRejectionAfterCompletion(t *testing.T) {
	fake, client := newFake(t)
	fake.reply("PATCH", repoAPI+"/pullrequests/5", 200, pr(5, "active", map[string]any{"mergeStatus": "rejectedByPolicy"}))
	_, err := (&Forge{Client: client}).Merge(t.Context(), repository, 5, "head-sha")
	if err == nil || Classify(err).Transient || !strings.Contains(err.Error(), "policy") {
		t.Fatalf("err = %v", err)
	}
}

func TestUpdateBranchIsRefused(t *testing.T) {
	err := (&Forge{}).UpdateBranch(t.Context(), repository, 5)
	var transient *forge.TransientError
	if err == nil || errors.As(err, &transient) {
		t.Fatalf("err = %v", err)
	}
}

func TestReviewsAreVotesPeopleCast(t *testing.T) {
	fake, client := newFake(t)
	vote := func(who string, at string) map[string]any {
		return map[string]any{
			"properties": map[string]any{"CodeReviewThreadType": map[string]any{"$type": "System.String", "$value": "VoteUpdate"}},
			"comments":   []any{map[string]any{"commentType": "system", "publishedDate": at, "author": map[string]any{"uniqueName": who}}},
		}
	}
	fake.reply("GET", repoAPI+"/pullRequests/5/threads", 200, map[string]any{"value": []any{
		vote("bob@contoso.com", "2026-12-14T11:00:00Z"),
		vote("Build\\8b2e", "2026-12-14T09:00:00Z"),
		vote("alice@contoso.com", "2026-12-14T10:00:00Z"),
		map[string]any{"comments": []any{map[string]any{"content": "Looks fine", "author": map[string]any{"uniqueName": "carol@contoso.com"}}}},
	}})
	reviews, err := (&Forge{Client: client}).Reviews(t.Context(), repository, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(reviews) != 3 || reviews[0].Login != "Build\\8b2e" || !reviews[0].Bot || reviews[1].Login != "alice@contoso.com" || reviews[1].Bot || reviews[2].Login != "bob@contoso.com" {
		t.Fatalf("reviews = %+v", reviews)
	}
}

func TestCommentStartsAClosedThread(t *testing.T) {
	fake, client := newFake(t)
	fake.reply("POST", repoAPI+"/pullRequests/5/threads", 200, map[string]any{"id": 1})
	if err := (&Forge{Client: client}).Comment(t.Context(), repository, 5, "Merged by Machinist"); err != nil {
		t.Fatal(err)
	}
	body := fake.last().body
	comments := body["comments"].([]any)
	if body["status"] != "closed" || comments[0].(map[string]any)["content"] != "Merged by Machinist" {
		t.Fatalf("body = %v", body)
	}
}

func TestForgeRefusesAGitHubRepository(t *testing.T) {
	if _, err := (&Forge{}).FindPR(t.Context(), "owner/repo", "b"); err == nil {
		t.Fatal("an owner/name repository reached Azure DevOps")
	}
}

func TestEnvironmentSendsTheTokenToTheRepositoryAlone(t *testing.T) {
	env, err := Environment("pat-secret", repository)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(env, "\n")
	for _, want := range []string{
		"MACHINIST_FORGE=azure-devops",
		"MACHINIST_REPO_URL=https://dev.azure.com/contoso/My%20Project/_git/api",
		"AZURE_DEVOPS_TOKEN=pat-secret",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_KEY_4=http.https://dev.azure.com/contoso/My%20Project/_git/api.extraHeader",
		"GIT_CONFIG_VALUE_4=Authorization: Basic OnBhdC1zZWNyZXQ=",
		"GIT_CONFIG_KEY_1=http.extraHeader",
		"GIT_CONFIG_VALUE_1=",
	} {
		if !strings.Contains(joined, want+"\n") && !strings.HasSuffix(joined, want) {
			t.Errorf("environment lacks %q:\n%s", want, joined)
		}
	}
	for _, bad := range []string{"", "a\nb"} {
		if _, err := Environment(bad, repository); err == nil {
			t.Errorf("token %q was accepted", bad)
		}
	}
	if _, err := Environment("t", "owner/repo"); err == nil {
		t.Error("a GitHub repository was accepted")
	}
}

func TestTimeReadsEveryShapeAzureDevOpsWrites(t *testing.T) {
	for input, want := range map[string]string{
		`"2026-12-14T09:00:00.1234567Z"`: "2026-12-14T09:00:00Z",
		`"2026-12-14T09:00:00Z"`:         "2026-12-14T09:00:00Z",
		`"0001-01-01T00:00:00"`:          "0001-01-01T00:00:00Z",
		`null`:                           "0001-01-01T00:00:00Z",
	} {
		var got Time
		if err := json.Unmarshal([]byte(input), &got); err != nil {
			t.Fatalf("%s: %v", input, err)
		}
		if got.Truncate(time.Second).Format(time.RFC3339) != want {
			t.Errorf("%s = %s, want %s", input, got.Format(time.RFC3339), want)
		}
	}
}
