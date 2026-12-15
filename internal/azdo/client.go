package azdo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/forge"
)

const (
	// DefaultBaseURL is Azure DevOps Services.
	DefaultBaseURL = "https://dev.azure.com"
	apiVersion     = "7.1"
	// policyVersion is the version of the policy evaluations API, which is
	// still a preview.
	policyVersion  = "7.1-preview.1"
	requestTimeout = 30 * time.Second
	maxBodyBytes   = 8 << 20
	maxErrorBytes  = 512
)

// Client calls the Azure DevOps REST API.
type Client struct {
	// BaseURL is DefaultBaseURL unless a test sets it.
	BaseURL     string
	Credentials Credentials
	HTTP        *http.Client
}

// New is a client for dev.azure.com that signs its calls with credentials.
func New(credentials Credentials) *Client {
	return &Client{BaseURL: DefaultBaseURL, Credentials: credentials, HTTP: &http.Client{Timeout: requestTimeout}}
}

// Error is an answer from Azure DevOps that was not a success.
type Error struct {
	Operation string
	Status    int
	// Message is Azure DevOps' own explanation, such as "TF401019: The Git
	// repository with name or identifier api does not exist".
	Message string
	// RetryAfter is how long Azure DevOps asked Machinist to wait, if it did.
	RetryAfter time.Duration
}

func (e *Error) Error() string {
	message := fmt.Sprintf("Azure DevOps %s failed (HTTP %d)", e.Operation, e.Status)
	if e.Message != "" {
		message += ": " + e.Message
	}
	return message
}

// Classify reads an Azure DevOps failure. Authentication failures count as
// transient, as they do for GitHub: a token can be renewed, and a person can
// fix the setup while the job waits.
func Classify(err error) forge.Class {
	if err == nil {
		return forge.Class{}
	}
	var failure *Error
	if errors.As(err, &failure) {
		status := failure.Status
		class := forge.Class{NotFound: status == http.StatusNotFound, RateLimit: status == http.StatusTooManyRequests}
		// 203 is the sign-in page Azure DevOps serves for a token it does
		// not accept.
		class.Transient = class.RateLimit || status >= 500 || status == http.StatusRequestTimeout ||
			status == http.StatusUnauthorized || status == http.StatusNonAuthoritativeInfo
		class.Permanent = status >= 400 && status < 500 && !class.Transient
		return class
	}
	var auth *AuthError
	if errors.As(err, &auth) {
		return forge.Class{Transient: true}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return forge.Class{Transient: true}
	}
	var netErr net.Error
	var urlErr *url.Error
	if errors.As(err, &netErr) || errors.As(err, &urlErr) {
		return forge.Class{Transient: true}
	}
	return forge.Class{}
}

// repoPath is the path of a repository's Git API.
func repoPath(repo forge.Repo) string {
	return "/" + url.PathEscape(repo.Owner) + "/" + url.PathEscape(repo.Project) + "/_apis/git/repositories/" + url.PathEscape(repo.Name)
}

// pathOrganization is the organization a request path, which starts at it,
// is for.
func pathOrganization(path string) string {
	first, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	organization, err := url.PathUnescape(first)
	if err != nil {
		return first
	}
	return organization
}

// do sends one request. path starts at the organization; query must not set
// api-version, which do adds. A reply other than 2xx is an *Error.
func (c *Client) do(ctx context.Context, operation, method, path string, query url.Values, version string, body, reply any) error {
	if query == nil {
		query = url.Values{}
	}
	query.Set("api-version", version)
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, base+path+"?"+query.Encode(), payload)
	if err != nil {
		return err
	}
	authorization, err := c.Credentials.Authorization(ForOrganization(ctx, pathOrganization(path)))
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", authorization)
	request.Header.Set("Accept", "application/json")
	if body != nil {
		contentType := "application/json"
		if _, ok := body.(JSONPatch); ok {
			contentType = "application/json-patch+json"
		}
		request.Header.Set("Content-Type", contentType)
	}
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: requestTimeout}
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("azure devops: %s: %w", operation, err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxBodyBytes+1))
	if err != nil {
		return fmt.Errorf("azure devops: %s: %w", operation, err)
	}
	if len(data) > maxBodyBytes {
		return fmt.Errorf("azure devops: %s: the answer exceeds 8 MiB", operation)
	}
	// Azure DevOps answers a token it does not accept with 203 and a sign-in
	// page, not 401.
	if response.StatusCode == http.StatusNonAuthoritativeInfo || response.StatusCode < 200 || response.StatusCode > 299 {
		return answerError(operation, response, data)
	}
	if reply == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, reply); err != nil {
		return fmt.Errorf("azure devops: %s: read the answer: %w", operation, err)
	}
	return nil
}

func answerError(operation string, response *http.Response, data []byte) *Error {
	failure := &Error{Operation: operation, Status: response.StatusCode}
	if response.StatusCode == http.StatusNonAuthoritativeInfo {
		failure.Message = "Azure DevOps did not accept the credentials; check the personal access token or service principal"
	} else {
		var reply struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(data, &reply) == nil && reply.Message != "" {
			failure.Message = reply.Message
		} else {
			failure.Message = strings.TrimSpace(string(data))
		}
	}
	if len(failure.Message) > maxErrorBytes {
		failure.Message = strings.ToValidUTF8(failure.Message[:maxErrorBytes], "") + "…"
	}
	if seconds, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && seconds > 0 {
		failure.RetryAfter = time.Duration(seconds) * time.Second
	}
	return failure
}

// parse reads a repository and refuses one that is not on Azure DevOps.
func parse(repository string) (forge.Repo, error) {
	repo, err := forge.ParseRepo(repository)
	if err != nil {
		return forge.Repo{}, err
	}
	if repo.Provider != forge.AzureDevOps {
		return forge.Repo{}, fmt.Errorf("%s is not an Azure DevOps repository", repository)
	}
	return repo, nil
}
