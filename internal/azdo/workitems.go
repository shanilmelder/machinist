package azdo

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// commentsVersion is the version of the work item comments API, which is
	// still a preview.
	commentsVersion = "7.1-preview.4"
	// connectionVersion is the version of the connection data API.
	connectionVersion = "7.1-preview.1"
	// workItemBatch is the most work items one batch read returns.
	workItemBatch = 200
	// updatesPage is the most updates of a work item one read returns.
	updatesPage = 200
	// maxUpdatePages bounds how far back Machinist reads a work item's history.
	maxUpdatePages = 10
	// commentsPage is the most comments one read returns.
	commentsPage = 200
)

// Work item state categories, which every process's states belong to.
const (
	CategoryProposed   = "Proposed"
	CategoryInProgress = "InProgress"
	CategoryResolved   = "Resolved"
	CategoryCompleted  = "Completed"
	CategoryRemoved    = "Removed"
)

// ErrLongHistory means a work item has more updates than Machinist reads.
var ErrLongHistory = errors.New("the work item's history is longer than Machinist reads")

// JSONPatch is a JSON Patch document, the body work item updates take.
type JSONPatch []PatchOperation

// PatchOperation is one step of a JSON Patch.
type PatchOperation struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value,omitempty"`
}

// WorkItem is an Azure Boards work item.
type WorkItem struct {
	ID     int            `json:"id"`
	Rev    int            `json:"rev"`
	Fields WorkItemFields `json:"fields"`
}

// WorkItemFields are the fields Machinist reads.
type WorkItemFields struct {
	Title              string `json:"System.Title"`
	Description        string `json:"System.Description"`
	ReproSteps         string `json:"Microsoft.VSTS.TCM.ReproSteps"`
	AcceptanceCriteria string `json:"Microsoft.VSTS.Common.AcceptanceCriteria"`
	State              string `json:"System.State"`
	Type               string `json:"System.WorkItemType"`
	Project            string `json:"System.TeamProject"`
	AreaPath           string `json:"System.AreaPath"`
	Tags               string `json:"System.Tags"`
	ChangedDate        Time   `json:"System.ChangedDate"`
	// AssignedTo is who the work item is assigned to, if anyone.
	AssignedTo identity `json:"System.AssignedTo"`
}

// workItemFields are the reference names of WorkItemFields, for batch reads.
var workItemFields = []string{
	"System.Title", "System.Description", "Microsoft.VSTS.TCM.ReproSteps", "Microsoft.VSTS.Common.AcceptanceCriteria",
	"System.State", "System.WorkItemType", "System.TeamProject", "System.AreaPath", "System.Tags", "System.ChangedDate",
	"System.AssignedTo",
}

// Assignee is the sign-in name of whoever the work item is assigned to, or
// empty when it is assigned to no one.
func (f WorkItemFields) Assignee() string { return f.AssignedTo.UniqueName }

// TagList is the work item's tags.
func (f WorkItemFields) TagList() []string { return SplitTags(f.Tags) }

// SplitTags reads System.Tags, which Azure DevOps writes "a; b".
func SplitTags(tags string) []string {
	var list []string
	for _, tag := range strings.Split(tags, ";") {
		if tag = strings.TrimSpace(tag); tag != "" {
			list = append(list, tag)
		}
	}
	return list
}

// JoinTags writes tags as System.Tags.
func JoinTags(tags []string) string { return strings.Join(tags, "; ") }

// HasTag reports whether tags hold tag, in any case, as Azure DevOps compares
// them.
func HasTag(tags []string, tag string) bool {
	for _, have := range tags {
		if strings.EqualFold(have, tag) {
			return true
		}
	}
	return false
}

// WorkItemURL links to a work item in the web.
func WorkItemURL(organization, project string, id int) string {
	return DefaultBaseURL + "/" + url.PathEscape(organization) + "/" + url.PathEscape(project) + "/_workitems/edit/" + strconv.Itoa(id)
}

func orgPath(organization string) string { return "/" + url.PathEscape(organization) }

func projectPath(organization, project string) string {
	return orgPath(organization) + "/" + url.PathEscape(project)
}

// QuoteWIQL quotes a string for a WIQL query.
func QuoteWIQL(value string) string { return "'" + strings.ReplaceAll(value, "'", "''") + "'" }

// WIQLTime writes a time for a WIQL query run with time precision.
func WIQLTime(at time.Time) string { return QuoteWIQL(at.UTC().Format("2006-01-02T15:04:05.0000000Z")) }

// QueryWorkItems runs a WIQL query in a project and returns the IDs it finds,
// in the query's order, at most top of them.
func (c *Client) QueryWorkItems(ctx context.Context, organization, project, wiql string, top int) ([]int, error) {
	query := url.Values{"timePrecision": {"true"}, "$top": {strconv.Itoa(top)}}
	var reply struct {
		WorkItems []struct {
			ID int `json:"id"`
		} `json:"workItems"`
	}
	if err := c.do(ctx, "query work items", http.MethodPost, projectPath(organization, project)+"/_apis/wit/wiql", query, apiVersion, map[string]string{"query": wiql}, &reply); err != nil {
		return nil, err
	}
	ids := make([]int, 0, len(reply.WorkItems))
	for _, item := range reply.WorkItems {
		ids = append(ids, item.ID)
	}
	return ids, nil
}

// WorkItems reads work items by ID, in the order asked. One that is gone, or
// that the credentials cannot see, is left out.
func (c *Client) WorkItems(ctx context.Context, organization string, ids []int) ([]WorkItem, error) {
	var items []WorkItem
	for start := 0; start < len(ids); start += workItemBatch {
		batch := ids[start:min(start+workItemBatch, len(ids))]
		body := map[string]any{"ids": batch, "fields": workItemFields, "errorPolicy": "omit"}
		var reply struct {
			Value []*WorkItem `json:"value"`
		}
		if err := c.do(ctx, "read work items", http.MethodPost, orgPath(organization)+"/_apis/wit/workitemsbatch", nil, apiVersion, body, &reply); err != nil {
			return nil, err
		}
		for _, item := range reply.Value {
			if item != nil {
				items = append(items, *item)
			}
		}
	}
	return items, nil
}

// WorkItem reads one work item.
func (c *Client) WorkItem(ctx context.Context, organization string, id int) (WorkItem, error) {
	var item WorkItem
	query := url.Values{"fields": {strings.Join(workItemFields, ",")}}
	err := c.do(ctx, "read work item", http.MethodGet, orgPath(organization)+"/_apis/wit/workitems/"+strconv.Itoa(id), query, apiVersion, nil, &item)
	return item, err
}

// FieldChange is one field's change in a work item update.
type FieldChange struct {
	OldValue any `json:"oldValue"`
	NewValue any `json:"newValue"`
}

// WorkItemUpdate is one revision of a work item: who made it and what it
// changed.
type WorkItemUpdate struct {
	Rev         int                    `json:"rev"`
	RevisedBy   identity               `json:"revisedBy"`
	RevisedDate Time                   `json:"revisedDate"`
	Fields      map[string]FieldChange `json:"fields"`
}

// RevisedByName is who made the update, as Azure DevOps names them: their
// sign-in email for a person.
func (u WorkItemUpdate) RevisedByName() string { return u.RevisedBy.UniqueName }

// ChangedAt is when the update was made.
func (u WorkItemUpdate) ChangedAt() time.Time {
	if changed, ok := u.Fields["System.ChangedDate"]; ok {
		if text, ok := changed.NewValue.(string); ok {
			var at Time
			if at.UnmarshalJSON([]byte(strconv.Quote(text))) == nil && !at.IsZero() {
				return at.Time
			}
		}
	}
	return u.RevisedDate.Time
}

// Updates reads a work item's history, oldest first. It fails with
// ErrLongHistory rather than return part of it.
func (c *Client) Updates(ctx context.Context, organization string, id int) ([]WorkItemUpdate, error) {
	var updates []WorkItemUpdate
	for page := 0; ; page++ {
		if page == maxUpdatePages {
			return nil, ErrLongHistory
		}
		query := url.Values{"$top": {strconv.Itoa(updatesPage)}, "$skip": {strconv.Itoa(page * updatesPage)}}
		var reply struct {
			Value []WorkItemUpdate `json:"value"`
		}
		if err := c.do(ctx, "read work item history", http.MethodGet, orgPath(organization)+"/_apis/wit/workItems/"+strconv.Itoa(id)+"/updates", query, apiVersion, nil, &reply); err != nil {
			return nil, err
		}
		updates = append(updates, reply.Value...)
		if len(reply.Value) < updatesPage {
			return updates, nil
		}
	}
}

// UpdateWorkItem applies patch to a work item, which must still be at
// revision rev, so a change made meanwhile is never overwritten.
func (c *Client) UpdateWorkItem(ctx context.Context, organization string, id, rev int, patch JSONPatch) (WorkItem, error) {
	body := append(JSONPatch{{Op: "test", Path: "/rev", Value: rev}}, patch...)
	var item WorkItem
	err := c.do(ctx, "update work item", http.MethodPatch, orgPath(organization)+"/_apis/wit/workitems/"+strconv.Itoa(id), nil, apiVersion, body, &item)
	return item, err
}

// WorkItemComment is a comment in a work item's discussion. Text is HTML.
type WorkItemComment struct {
	ID          int      `json:"id"`
	Text        string   `json:"text"`
	CreatedBy   identity `json:"createdBy"`
	CreatedDate Time     `json:"createdDate"`
	IsDeleted   bool     `json:"isDeleted"`
}

// Author is who wrote the comment: their sign-in email for a person.
func (c WorkItemComment) Author() string { return c.CreatedBy.UniqueName }

// Comments reads a work item's discussion, oldest first, at most maxPages
// pages of it. more is true when there was more to read.
func (c *Client) Comments(ctx context.Context, organization, project string, id, maxPages int) (comments []WorkItemComment, more bool, err error) {
	path := projectPath(organization, project) + "/_apis/wit/workItems/" + strconv.Itoa(id) + "/comments"
	continuation := ""
	for page := 0; ; page++ {
		if page == maxPages {
			return comments, true, nil
		}
		query := url.Values{"$top": {strconv.Itoa(commentsPage)}, "order": {"asc"}}
		if continuation != "" {
			query.Set("continuationToken", continuation)
		}
		var reply struct {
			Comments          []WorkItemComment `json:"comments"`
			ContinuationToken string            `json:"continuationToken"`
		}
		if err := c.do(ctx, "read work item comments", http.MethodGet, path, query, commentsVersion, nil, &reply); err != nil {
			return nil, false, err
		}
		comments = append(comments, reply.Comments...)
		if reply.ContinuationToken == "" || len(reply.Comments) == 0 {
			return comments, false, nil
		}
		continuation = reply.ContinuationToken
	}
}

// AddComment adds an HTML comment to a work item's discussion.
func (c *Client) AddComment(ctx context.Context, organization, project string, id int, html string) error {
	path := projectPath(organization, project) + "/_apis/wit/workItems/" + strconv.Itoa(id) + "/comments"
	return c.do(ctx, "comment on work item", http.MethodPost, path, nil, commentsVersion, map[string]string{"text": html}, nil)
}

// WorkItemState is one state a work item type can be in.
type WorkItemState struct {
	Name     string `json:"name"`
	Category string `json:"category"`
}

// States lists the states of a work item type, in the process's order.
func (c *Client) States(ctx context.Context, organization, project, workItemType string) ([]WorkItemState, error) {
	var reply struct {
		Value []WorkItemState `json:"value"`
	}
	path := projectPath(organization, project) + "/_apis/wit/workitemtypes/" + url.PathEscape(workItemType) + "/states"
	err := c.do(ctx, "read work item states", http.MethodGet, path, nil, apiVersion, nil, &reply)
	return reply.Value, err
}

// Identity is who a set of credentials signs in to Azure DevOps as.
type Identity struct {
	// ID is the identity's lasting ID in the organization.
	ID string
	// Name is their display name.
	Name string
	// Email is their sign-in name, as work item history names them.
	Email string
}

// SignedIn reads who the credentials sign in as, which also proves they work.
func (c *Client) SignedIn(ctx context.Context, organization string) (string, error) {
	identity, err := c.Identity(ctx, organization)
	if err != nil {
		return "", err
	}
	if identity.Name != "" {
		return identity.Name, nil
	}
	return identity.ID, nil
}

// Identity reads who the credentials sign in as.
func (c *Client) Identity(ctx context.Context, organization string) (Identity, error) {
	var reply struct {
		AuthenticatedUser struct {
			ProviderDisplayName string `json:"providerDisplayName"`
			CustomDisplayName   string `json:"customDisplayName"`
			ID                  string `json:"id"`
			Properties          struct {
				Account struct {
					Value string `json:"$value"`
				} `json:"Account"`
			} `json:"properties"`
		} `json:"authenticatedUser"`
	}
	if err := c.do(ctx, "sign in", http.MethodGet, orgPath(organization)+"/_apis/connectionData", nil, connectionVersion, nil, &reply); err != nil {
		return Identity{}, err
	}
	user := reply.AuthenticatedUser
	if user.ID == "" {
		return Identity{}, fmt.Errorf("azure devops: sign in: %s did not accept the credentials", organization)
	}
	name := user.CustomDisplayName
	if name == "" {
		name = user.ProviderDisplayName
	}
	return Identity{ID: user.ID, Name: name, Email: strings.ToLower(strings.TrimSpace(user.Properties.Account.Value))}, nil
}
