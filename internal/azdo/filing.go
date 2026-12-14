package azdo

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Work item link types, as relations name them. A relation is added to the
// work item it is about: a work item's Predecessor link points at the work
// item it waits on, and its Parent link at the work item it is part of.
const (
	LinkPredecessor = "System.LinkTypes.Dependency-Reverse"
	LinkParent      = "System.LinkTypes.Hierarchy-Reverse"
)

// WorkItemType is one type of work item a project's process has.
type WorkItemType struct {
	Name       string `json:"name"`
	IsDisabled bool   `json:"isDisabled"`
}

// WorkItemTypes lists the work item types a project can file, leaving out
// those its process turned off.
func (c *Client) WorkItemTypes(ctx context.Context, organization, project string) ([]string, error) {
	var reply struct {
		Value []WorkItemType `json:"value"`
	}
	if err := c.do(ctx, "read work item types", http.MethodGet, projectPath(organization, project)+"/_apis/wit/workitemtypes", nil, apiVersion, nil, &reply); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(reply.Value))
	for _, kind := range reply.Value {
		if !kind.IsDisabled && kind.Name != "" {
			names = append(names, kind.Name)
		}
	}
	return names, nil
}

// CreateWorkItem files a work item of a type in a project, with the fields
// and relations patch sets.
func (c *Client) CreateWorkItem(ctx context.Context, organization, project, workItemType string, patch JSONPatch) (WorkItem, error) {
	var item WorkItem
	path := projectPath(organization, project) + "/_apis/wit/workitems/$" + url.PathEscape(workItemType)
	err := c.do(ctx, "file work item", http.MethodPost, path, nil, apiVersion, patch, &item)
	return item, err
}

// WorkItemAPIURL is the address a relation uses to name a work item.
func (c *Client) WorkItemAPIURL(organization string, id int) string {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	return base + orgPath(organization) + "/_apis/wit/workItems/" + strconv.Itoa(id)
}

// AddRelation is the patch operation that links a work item to another.
func (c *Client) AddRelation(organization, link string, id int) PatchOperation {
	return PatchOperation{Op: "add", Path: "/relations/-", Value: map[string]string{"rel": link, "url": c.WorkItemAPIURL(organization, id)}}
}
