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

type commentUpload struct {
	Name string `json:"name"`
	Data []byte `json:"dataBase64"`
}

type commentPost struct {
	Anchor      *int64                `json:"anchor"`
	RetryKey    string                `json:"retryKey"`
	Payload     []byte                `json:"payloadBase64"`
	Audience    jobdb.CommentAudience `json:"audience,omitempty"`
	Attachments []commentUpload       `json:"attachments,omitempty"`
}

type commentError struct {
	Code string `json:"code"`
}

type mixedCommentChapter struct {
	jobdb.ChapterPositionV2
	Kind      string                    `json:"kind"`
	Chapter   *runtimeapi.ChapterRecord `json:"chapter,omitempty"`
	Interlude *jobdb.CommentV2          `json:"interlude,omitempty"`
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
	{jobdb.ErrCommentsUnsupported, 501, "comments_unsupported"},
	{jobdb.ErrInvalidComment, 400, "invalid_comment"},
	{jobdb.ErrCommentNotReady, 409, "comment_not_ready"},
	{jobdb.ErrCommentStaleAnchor, 409, "comment_stale_anchor"},
	{jobdb.ErrCommentJobTerminal, 409, "comment_job_terminal"},
	{jobdb.ErrCommentRetryConflict, 409, "comment_retry_conflict"},
	{jobdb.ErrCommentNotFound, 404, "comment_not_found"},
	{jobdb.ErrJobNotFound, 404, "job_not_found"},
	{jobdb.ErrExecutionLeaseLost, 409, "execution_lease_lost"},
	{jobdb.ErrLeasePermissionDenied, 403, "lease_permission_denied"},
	{jobdb.ErrCellForbidden, 403, "comment_forbidden"},
	{jobdb.ErrProjectUnavailable, 403, "project_unavailable"},
	{jobdb.ErrProjectAccessDenied, 403, "project_access_denied"},
}

func commentPath(read jobdb.CommentReadV2) string {
	path := "/v2/tenants/" + url.PathEscape(read.JobKey.TenantId) + "/jobs/" + url.PathEscape(read.JobKey.JobId)
	if read.Task != nil {
		path += "/leases/" + url.PathEscape(read.Task.LeaseID)
	}
	return path + "/comments"
}

func (r *Runtime) commentRequest(ctx context.Context, method string, read jobdb.CommentReadV2, suffix string, body, result any) (*http.Response, error) {
	var sentAt time.Time
	if method == http.MethodPatch && suffix == "/invocation" {
		sentAt = time.Now()
	}
	return r.commentRequestAt(ctx, method, read, commentPath(read)+suffix, body, result, sentAt)
}

func (r *Runtime) commentRequestAt(ctx context.Context, method string, read jobdb.CommentReadV2, path string, body, result any, sentAt time.Time) (*http.Response, error) {
	if read.JobKey.Validate() != nil {
		return nil, jobdb.ErrInvalidComment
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
		return nil, fmt.Errorf("JobDB comment HTTP %d: %s", response.StatusCode, responseErr.Code)
	}
	if result != nil {
		defer response.Body.Close()
		if err := json.NewDecoder(response.Body).Decode(result); err != nil {
			return nil, err
		}
	}
	return response, nil
}

func (r *Runtime) PostCommentV2(ctx context.Context, request jobdb.PostCommentV2Request) (result jobdb.CommentV2, err error) {
	body := commentPost{Anchor: &request.Anchor, RetryKey: request.RetryKey, Payload: request.Payload, Audience: request.Audience}
	if len(request.ArtifactUploads) > maxCommentArtifacts {
		return result, jobdb.ErrInvalidComment
	}
	var total int64
	for _, upload := range request.ArtifactUploads {
		if upload.Open == nil || upload.Size < 0 || upload.Size > maxCommentArtifactBytes-total {
			return result, jobdb.ErrInvalidComment
		}
		reader, err := upload.Open()
		if err != nil {
			return result, err
		}
		if reader == nil {
			return result, jobdb.ErrInvalidComment
		}
		data, err := io.ReadAll(io.LimitReader(reader, upload.Size+1))
		closeErr := reader.Close()
		if err != nil || closeErr != nil || int64(len(data)) != upload.Size {
			return result, jobdb.ErrInvalidComment
		}
		total += upload.Size
		body.Attachments = append(body.Attachments, commentUpload{Name: upload.Name, Data: data})
	}
	_, err = r.commentRequest(ctx, http.MethodPost, jobdb.CommentReadV2{JobKey: request.JobKey}, "", body, &result)
	return
}

func commentQuery(after int64, limit int, through *int64) url.Values {
	query := url.Values{"after": {strconv.FormatInt(after, 10)}, "limit": {strconv.Itoa(limit)}}
	if through != nil {
		query.Set("through", strconv.FormatInt(*through, 10))
	}
	return query
}

func (r *Runtime) ListCommentsV2(ctx context.Context, request jobdb.ListCommentsV2Request) (result jobdb.CommentPageV2, err error) {
	_, err = r.commentRequest(ctx, http.MethodGet, request.CommentReadV2, "?"+commentQuery(request.After, request.Limit, request.Through).Encode(), nil, &result)
	return
}

func (r *Runtime) CommentStartupV2(ctx context.Context, task jobdb.CommentTaskAccess) (result jobdb.CommentStartupV2, err error) {
	_, err = r.commentRequest(ctx, http.MethodGet, jobdb.CommentReadV2{JobKey: task.JobKey, Task: &task}, "/startup", nil, &result)
	return
}

func (r *Runtime) ListStartupCommentsV2(ctx context.Context, task jobdb.CommentTaskAccess, snapshot jobdb.CommentStartupV2, after int64, limit int) (result jobdb.CommentPageV2, err error) {
	query := commentQuery(after, limit, &snapshot.Through)
	if snapshot.LastResultOrdinal != nil {
		query.Set("lastResultOrdinal", strconv.FormatInt(*snapshot.LastResultOrdinal, 10))
	}
	_, err = r.commentRequest(ctx, http.MethodGet, jobdb.CommentReadV2{JobKey: task.JobKey, Task: &task}, "/startup/comments?"+query.Encode(), nil, &result)
	return
}

func (r *Runtime) GetCommentV2(ctx context.Context, request jobdb.GetCommentV2Request) (result jobdb.CommentV2, err error) {
	if request.ID == "" {
		return result, jobdb.ErrCommentNotFound
	}
	_, err = r.commentRequest(ctx, http.MethodGet, request.CommentReadV2, "/"+url.PathEscape(request.ID), nil, &result)
	return
}

func (r *Runtime) OpenCommentArtifactV2(ctx context.Context, request jobdb.OpenCommentArtifactV2Request) (jobdb.ArtifactReader, error) {
	response, err := r.commentRequest(ctx, http.MethodGet, request.CommentReadV2, "/"+url.PathEscape(request.ID)+"/artifacts/"+url.PathEscape(request.Name), nil, nil)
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
	read := jobdb.CommentReadV2{JobKey: request.JobKey}
	path := strings.TrimSuffix(commentPath(read), "/comments") + "/chapters?" + query.Encode()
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
