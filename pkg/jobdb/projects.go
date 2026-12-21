package jobdb

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Project is the public identity of a tenant. Internal tenant keys, signed
// documents and retained execution bytes continue to contain the immutable ID.
// A project name is descriptive and must never be used as a resource address.
type Project struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Metadata    json.RawMessage `json:"metadata"`
	Revision    string          `json:"revision"`
	CreatedAt   time.Time       `json:"createdAt"`
}

type CreateProjectRequest struct {
	RequestID   string          `json:"requestId"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Metadata    json.RawMessage `json:"metadata,omitempty"`
}

// ProjectCreation is an immutable receipt; retries return these original bytes,
// even if the project has since been deleted.
type ProjectCreation struct {
	Project  Project         `json:"project"`
	Body     json.RawMessage `json:"body"`
	Status   int             `json:"status"`
	ETag     string          `json:"etag"`
	Location string          `json:"location"`
}

type ListProjectsRequest struct {
	Name, PageToken string
	PageSize        int
}

type ListProjectsResponse struct {
	Projects      []Project `json:"projects"`
	NextPageToken string    `json:"nextPageToken,omitempty"`
}

type DeleteProjectRequest struct{ ID, IfMatch string }

// ProjectCatalog is additive: implementing it does not change the legacy runtime
// interfaces or select a different HTTP transport for existing clients.
type ProjectCatalog interface {
	CreateProject(context.Context, CreateProjectRequest) (ProjectCreation, error)
	GetProject(context.Context, string) (Project, error)
	ListProjects(context.Context, ListProjectsRequest) (ListProjectsResponse, error)
	DeleteProject(context.Context, DeleteProjectRequest) error
}

var (
	ErrInvalidProject              = errors.New("invalid project request")
	ErrProjectNotFound             = errors.New("project not found")
	ErrProjectConflict             = errors.New("project conflict or usage cannot be disproved")
	ErrProjectPreconditionRequired = errors.New("project If-Match is required")
	ErrProjectRevisionMismatch     = errors.New("project revision mismatch")
	ErrProjectUnavailable          = errors.New("project catalog unavailable or not installed")
	ErrProjectAccessDenied         = errors.New("project administration denied")
)
