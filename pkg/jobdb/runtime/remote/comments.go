package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/colony-2/jobdb-client/pkg/internal/commentinvocation"
	"github.com/colony-2/jobdb-client/pkg/jobdb/internal/runtimeapi"
	"github.com/colony-2/jobdb/pkg/jobdb"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const commentHTTPBodyLimit = 64 << 20

const (
	maxCommentArtifactBytes = 32 << 20
	maxCommentArtifacts     = 32
)

type interludeUpload = struct {
	DataBase64 []byte `json:"dataBase64"`
	Name       string `json:"name"`
}

type commentError struct {
	Code string `json:"code"`
}

type mixedCommentChapter struct {
	jobdb.ChapterPositionV2
	Kind      string                    `json:"kind"`
	Chapter   *runtimeapi.ChapterRecord `json:"chapter,omitempty"`
	Interlude *jobdb.Interlude          `json:"interlude,omitempty"`
}

type mixedCommentPage struct {
	Snapshot jobdb.MixedChapterSnapshotV2 `json:"snapshot"`
	Items    []mixedCommentChapter        `json:"items"`
	Next     *jobdb.ChapterPositionV2     `json:"next,omitempty"`
}

var commentErrors = []struct {
	err    error
	status int
	code   string
}{
	{jobdb.ErrInterludeReadsUnsupported, 501, "comments_unsupported"},
	{jobdb.ErrInvalidInterlude, 400, "invalid_comment"},
	{jobdb.ErrInterludeNotReady, 409, "comment_not_ready"},
	{jobdb.ErrInterludeStaleAnchor, 409, "comment_stale_anchor"},
	{jobdb.ErrInterludeJobTerminal, 409, "comment_job_terminal"},
	{jobdb.ErrInterludeRetryConflict, 409, "comment_retry_conflict"},
	{jobdb.ErrInterludeNotFound, 404, "comment_not_found"},
	{jobdb.ErrJobNotFound, 404, "job_not_found"},
	{jobdb.ErrExecutionLeaseLost, 409, "execution_lease_lost"},
	{jobdb.ErrLeasePermissionDenied, 403, "lease_permission_denied"},
	{jobdb.ErrCellForbidden, 403, "comment_forbidden"},
	{jobdb.ErrProjectUnavailable, 403, "project_unavailable"},
	{jobdb.ErrProjectAccessDenied, 403, "project_access_denied"},
}

func (r *Runtime) commentPath(read jobdb.InterludeRead) string {
	scope := "/v2/tenants/"
	if r.projectScoped {
		scope = "/v2/projects/"
	}
	path := scope + url.PathEscape(read.JobKey.TenantId) + "/jobs/" + url.PathEscape(read.JobKey.JobId)
	if read.Task != nil {
		path += "/leases/" + url.PathEscape(read.Task.LeaseID)
	}
	return path + "/comments"
}

func (r *Runtime) commentRequest(ctx context.Context, method string, read jobdb.InterludeRead, suffix string, body, result any) (*http.Response, error) {
	var sentAt time.Time
	if method == http.MethodPatch && suffix == "/invocation" {
		sentAt = time.Now()
	}
	return r.commentRequestAt(ctx, method, read, r.commentPath(read)+suffix, body, result, sentAt)
}

func (r *Runtime) commentRequestAt(ctx context.Context, method string, read jobdb.InterludeRead, path string, body, result any, sentAt time.Time) (*http.Response, error) {
	if read.JobKey.Validate() != nil {
		return nil, jobdb.ErrInvalidInterlude
	}
	if read.Task != nil && (read.Task.JobKey != read.JobKey || read.Task.LeaseID == "" || read.Task.LeaseToken == "") {
		return nil, jobdb.ErrExecutionLeaseLost
	}
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	request, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(r.raw.Server, "/")+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if read.Task != nil {
		request.Header.Set("X-JobDB-Lease-Token", read.Task.LeaseToken)
		if id := commentinvocation.ID(ctx); id != "" && !isDelegationToken(read.Task.LeaseToken) {
			request.Header.Set(commentInvocationHeader, id)
		}
		if !sentAt.IsZero() {
			request.Header.Set(commentInvocationSentAtHeader, strconv.FormatInt(sentAt.UnixNano(), 10))
		}
	}
	return r.interludeResponse(request, result)
}

func (r *Runtime) interludeResponse(request *http.Request, result any) (*http.Response, error) {
	response, err := r.delegations.restricted.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != 200 {
		defer response.Body.Close()
		var responseErr commentError
		_ = json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&responseErr)
		for _, item := range commentErrors {
			if item.status == response.StatusCode && item.code == responseErr.Code {
				return nil, item.err
			}
		}
		if responseErr.Code == "invalid_delegation_credential" {
			return nil, jobdb.ErrExecutionLeaseLost
		}
		if responseErr.Code == "delegation_deadline_reached" {
			return nil, jobdb.ErrLeasePermissionDenied
		}
		return nil, fmt.Errorf("JobDB interlude HTTP %d: %s", response.StatusCode, responseErr.Code)
	}
	if result != nil {
		defer response.Body.Close()
		if err := json.NewDecoder(response.Body).Decode(result); err != nil {
			return nil, err
		}
	}
	return response, nil
}

func (r *Runtime) AppendChapter(ctx context.Context, request jobdb.AppendChapterRequest) (jobdb.AppendChapterResult, error) {
	if err := request.Validate(); err != nil {
		return jobdb.AppendChapterResult{}, err
	}
	if request.Kind != jobdb.ChapterInterlude {
		var kind *runtimeapi.AddChapterRequestKind
		if request.Kind == jobdb.ChapterNumbered {
			explicit := runtimeapi.Numbered
			kind = &explicit
		}
		return jobdb.AppendChapterResult{}, r.putChapter(ctx, *request.Numbered, kind)
	}
	receipt, err := r.appendInterlude(ctx, *request.Interlude)
	if err != nil {
		return jobdb.AppendChapterResult{}, err
	}
	return jobdb.AppendChapterResult{Interlude: &receipt}, nil
}

func (r *Runtime) appendInterlude(ctx context.Context, request jobdb.AppendInterludeRequest) (result jobdb.Interlude, err error) {
	body := runtimeapi.AppendInterludeRequest{Kind: runtimeapi.AppendInterludeRequestKind(jobdb.ChapterInterlude), Anchor: request.Anchor, RetryKey: request.RetryKey}
	if request.Payload != nil {
		body.PayloadBase64 = &request.Payload
	}
	if request.Audience != "" {
		audience := runtimeapi.AppendInterludeRequestAudience(request.Audience)
		body.Audience = &audience
	}
	if request.JobKey.Validate() != nil || len(request.ArtifactUploads) > maxCommentArtifacts {
		return result, jobdb.ErrInvalidInterlude
	}
	var attachments []interludeUpload
	var total int64
	for _, upload := range request.ArtifactUploads {
		if upload.Open == nil || upload.Size < 0 || upload.Size > maxCommentArtifactBytes-total {
			return result, jobdb.ErrInvalidInterlude
		}
		reader, err := upload.Open()
		if err != nil {
			return result, err
		}
		if reader == nil {
			return result, jobdb.ErrInvalidInterlude
		}
		data, err := io.ReadAll(io.LimitReader(reader, upload.Size+1))
		closeErr := reader.Close()
		if err != nil || closeErr != nil || int64(len(data)) != upload.Size {
			return result, jobdb.ErrInvalidInterlude
		}
		total += upload.Size
		attachments = append(attachments, interludeUpload{Name: upload.Name, DataBase64: data})
	}
	if len(attachments) != 0 {
		body.Attachments = &attachments
	}
	httpRequest, err := runtimeapi.NewAddChapterForJobRequest(r.raw.Server, request.JobKey.TenantId, request.JobKey.JobId, body)
	if err != nil {
		return result, err
	}
	_, err = r.interludeResponse(httpRequest.WithContext(ctx), &result)
	if err == nil && result.ID == "" {
		err = fmt.Errorf("JobDB returned an invalid interlude receipt")
	}
	return result, err
}

func commentQuery(after int64, limit int, through *int64) url.Values {
	query := url.Values{"after": {strconv.FormatInt(after, 10)}, "limit": {strconv.Itoa(limit)}}
	if through != nil {
		query.Set("through", strconv.FormatInt(*through, 10))
	}
	return query
}

func (r *Runtime) ListInterludes(ctx context.Context, request jobdb.ListInterludesRequest) (result jobdb.InterludePage, err error) {
	_, err = r.commentRequest(ctx, http.MethodGet, request.InterludeRead, "?"+commentQuery(request.After, request.Limit, request.Through).Encode(), nil, &result)
	return
}

func (r *Runtime) InterludeStartup(ctx context.Context, task jobdb.InterludeTaskAccess) (result jobdb.InterludeStartup, err error) {
	_, err = r.commentRequest(ctx, http.MethodGet, jobdb.InterludeRead{JobKey: task.JobKey, Task: &task}, "/startup", nil, &result)
	return
}

func (r *Runtime) ListStartupInterludes(ctx context.Context, task jobdb.InterludeTaskAccess, snapshot jobdb.InterludeStartup, after int64, limit int) (result jobdb.InterludePage, err error) {
	query := commentQuery(after, limit, &snapshot.Through)
	if snapshot.LastResultOrdinal != nil {
		query.Set("lastResultOrdinal", strconv.FormatInt(*snapshot.LastResultOrdinal, 10))
	}
	_, err = r.commentRequest(ctx, http.MethodGet, jobdb.InterludeRead{JobKey: task.JobKey, Task: &task}, "/startup/comments?"+query.Encode(), nil, &result)
	return
}

func (r *Runtime) GetInterlude(ctx context.Context, request jobdb.GetInterludeRequest) (result jobdb.Interlude, err error) {
	if request.ID == "" {
		return result, jobdb.ErrInterludeNotFound
	}
	_, err = r.commentRequest(ctx, http.MethodGet, request.InterludeRead, "/"+url.PathEscape(request.ID), nil, &result)
	return
}

func (r *Runtime) OpenInterludeArtifact(ctx context.Context, request jobdb.OpenInterludeArtifactRequest) (jobdb.ArtifactReader, error) {
	response, err := r.commentRequest(ctx, http.MethodGet, request.InterludeRead, "/"+url.PathEscape(request.ID)+"/artifacts/"+url.PathEscape(request.Name), nil, nil)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxCommentArtifactBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxCommentArtifactBytes || response.ContentLength >= 0 && response.ContentLength != int64(len(data)) {
		return nil, fmt.Errorf("invalid JobDB comment attachment size")
	}
	return commentArtifactReader{name: request.Name, data: data}, nil
}

func (r *Runtime) ListMixedChaptersV2(ctx context.Context, request jobdb.ListMixedChaptersV2Request) (jobdb.MixedChapterPageV2, error) {
	query := url.Values{"startOrdinal": {strconv.FormatInt(request.StartOrdinal, 10)}, "limit": {strconv.Itoa(request.Limit)}}
	if request.After != nil {
		query.Set("afterOrdinal", strconv.FormatInt(request.After.Ordinal, 10))
		query.Set("afterPosition", strconv.FormatInt(request.After.Position, 10))
	}
	if request.Snapshot != nil {
		query.Set("throughOrdinal", strconv.FormatInt(request.Snapshot.ThroughOrdinal, 10))
		query.Set("throughSequence", strconv.FormatInt(request.Snapshot.ThroughSequence, 10))
	}
	var wire mixedCommentPage
	read := jobdb.InterludeRead{JobKey: request.JobKey}
	path := strings.TrimSuffix(r.commentPath(read), "/comments") + "/chapters?" + query.Encode()
	if _, err := r.commentRequestAt(ctx, http.MethodGet, read, path, nil, &wire, time.Time{}); err != nil {
		return jobdb.MixedChapterPageV2{}, err
	}
	result := jobdb.MixedChapterPageV2{Snapshot: wire.Snapshot, Next: wire.Next, Items: make([]jobdb.MixedChapterV2, 0, len(wire.Items))}
	for _, item := range wire.Items {
		entry := jobdb.MixedChapterV2{ChapterPositionV2: item.ChapterPositionV2, Interlude: item.Interlude}
		switch {
		case item.Kind == "numbered" && item.Chapter != nil && item.Interlude == nil && item.Position == 0 && item.Ordinal == item.Chapter.Ordinal:
			chapter, err := fromAPIStoredChapter(*item.Chapter)
			if err != nil {
				return jobdb.MixedChapterPageV2{}, err
			}
			entry.Chapter = &chapter
		case item.Kind == "interlude" && item.Chapter == nil && item.Interlude != nil && item.Ordinal == item.Interlude.Anchor && item.Position > 0 && item.Position == item.Interlude.Sequence:
		default:
			return jobdb.MixedChapterPageV2{}, fmt.Errorf("invalid JobDB mixed chapter")
		}
		result.Items = append(result.Items, entry)
	}
	return result, nil
}
