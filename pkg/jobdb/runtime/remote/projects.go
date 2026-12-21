package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func projectResponseError(status int) error {
	switch status {
	case 400:
		return jobdb.ErrInvalidProject
	case 401, 403:
		return jobdb.ErrProjectAccessDenied
	case 404:
		return jobdb.ErrProjectNotFound
	case 409:
		return jobdb.ErrProjectConflict
	case 412:
		return jobdb.ErrProjectRevisionMismatch
	case 428:
		return jobdb.ErrProjectPreconditionRequired
	}
	return jobdb.ErrProjectUnavailable
}

func (r *Runtime) projectRequest(ctx context.Context, method, path string, body []byte, etag string) (*http.Response, []byte, error) {
	req, e := http.NewRequestWithContext(ctx, method, strings.TrimRight(r.raw.Server, "/")+path, bytes.NewReader(body))
	if e != nil {
		return nil, nil, e
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if etag != "" {
		req.Header.Set("If-Match", etag)
	}
	res, e := r.delegations.restricted.Do(req)
	if e != nil {
		return nil, nil, e
	}
	defer res.Body.Close()
	raw, e := io.ReadAll(io.LimitReader(res.Body, 20<<20))
	if e != nil {
		return nil, nil, e
	}
	if res.StatusCode >= 300 {
		return nil, nil, projectResponseError(res.StatusCode)
	}
	return res, raw, nil
}

func (r *Runtime) CreateProject(ctx context.Context, q jobdb.CreateProjectRequest) (jobdb.ProjectCreation, error) {
	raw, e := json.Marshal(q)
	if e != nil {
		return jobdb.ProjectCreation{}, jobdb.ErrInvalidProject
	}
	res, raw, e := r.projectRequest(ctx, "POST", "/v1/projects", raw, "")
	if e != nil {
		return jobdb.ProjectCreation{}, e
	}
	var p jobdb.Project
	if res.StatusCode != 201 || json.Unmarshal(raw, &p) != nil || p.ID == "" {
		return jobdb.ProjectCreation{}, jobdb.ErrProjectUnavailable
	}
	return jobdb.ProjectCreation{Project: p, Body: raw, Status: res.StatusCode, ETag: res.Header.Get("ETag"), Location: res.Header.Get("Location")}, nil
}

func (r *Runtime) GetProject(ctx context.Context, id string) (jobdb.Project, error) {
	_, raw, e := r.projectRequest(ctx, "GET", "/v1/projects/"+url.PathEscape(id), nil, "")
	if e != nil {
		return jobdb.Project{}, e
	}
	var out jobdb.Project
	if e = json.Unmarshal(raw, &out); e != nil {
		return out, fmt.Errorf("invalid project response: %w", e)
	}
	return out, nil
}

func (r *Runtime) ListProjects(ctx context.Context, q jobdb.ListProjectsRequest) (jobdb.ListProjectsResponse, error) {
	values := url.Values{}
	if q.Name != "" {
		values.Set("name", q.Name)
	}
	if q.PageToken != "" {
		values.Set("pageToken", q.PageToken)
	}
	if q.PageSize != 0 {
		values.Set("pageSize", strconv.Itoa(q.PageSize))
	}
	_, raw, e := r.projectRequest(ctx, "GET", "/v1/projects?"+values.Encode(), nil, "")
	var out jobdb.ListProjectsResponse
	if e == nil {
		e = json.Unmarshal(raw, &out)
	}
	return out, e
}

func (r *Runtime) DeleteProject(ctx context.Context, q jobdb.DeleteProjectRequest) error {
	res, _, e := r.projectRequest(ctx, "DELETE", "/v1/projects/"+url.PathEscape(q.ID), nil, q.IfMatch)
	if e == nil && res.StatusCode != 204 {
		return jobdb.ErrProjectUnavailable
	}
	return e
}

func isProjectError(err error) bool {
	for _, e := range []error{jobdb.ErrInvalidProject, jobdb.ErrProjectNotFound, jobdb.ErrProjectUnavailable, jobdb.ErrProjectConflict, jobdb.ErrProjectAccessDenied, jobdb.ErrProjectPreconditionRequired, jobdb.ErrProjectRevisionMismatch} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

func projectBodyError(raw []byte) error {
	var body struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return nil
	}
	switch body.Code {
	case "invalid_project":
		return jobdb.ErrInvalidProject
	case "project_not_found":
		return jobdb.ErrProjectNotFound
	case "project_unavailable":
		return jobdb.ErrProjectUnavailable
	case "project_conflict":
		return jobdb.ErrProjectConflict
	case "project_access_denied":
		return jobdb.ErrProjectAccessDenied
	case "project_precondition_required":
		return jobdb.ErrProjectPreconditionRequired
	case "project_revision_mismatch":
		return jobdb.ErrProjectRevisionMismatch
	}
	return nil
}
