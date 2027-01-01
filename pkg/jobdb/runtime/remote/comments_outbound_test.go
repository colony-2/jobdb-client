package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/colony-2/jobdb-client/pkg/internal/commentinvocation"
	"github.com/colony-2/jobdb-client/pkg/jobdb/internal/runtimeapi"
	"github.com/colony-2/jobdb/pkg/jobdb"
	"github.com/stretchr/testify/require"
)

type trackedCommentBody struct {
	io.Reader
	closed   bool
	closeErr error
}

func (body *trackedCommentBody) Close() error { body.closed = true; return body.closeErr }

type failingCommentReader struct{ err error }

func (reader failingCommentReader) Read([]byte) (int, error) { return 0, reader.err }

type commentZeroes struct{}

func (commentZeroes) Read(buffer []byte) (int, error) { clear(buffer); return len(buffer), nil }

func appendTestInterlude(t *testing.T, runtime *Runtime, uploads []jobdb.ArtifactUpload) (jobdb.AppendChapterResult, error) {
	t.Helper()
	anchor := int64(0)
	return runtime.AppendChapter(t.Context(), jobdb.AppendChapterRequest{Kind: jobdb.ChapterInterlude, Interlude: &jobdb.AppendInterludeRequest{
		JobKey: jobdb.JobKey{TenantId: "tenant", JobId: "job"}, Anchor: &anchor, RetryKey: "retry", ArtifactUploads: uploads,
	}})
}

func TestCommentArtifactUploadLimits(t *testing.T) {
	tracked := []*trackedCommentBody{}
	upload := func(size int64) jobdb.ArtifactUpload {
		return jobdb.ArtifactUpload{Name: "attachment", Size: size, Open: func() (io.ReadCloser, error) {
			body := &trackedCommentBody{Reader: io.LimitReader(commentZeroes{}, size)}
			tracked = append(tracked, body)
			return body, nil
		}}
	}
	sent := 0
	runtime, err := New("http://jobdb.invalid", &http.Client{Transport: infrastructureTransport(func(request *http.Request) (*http.Response, error) {
		defer request.Body.Close()
		sent++
		require.Equal(t, http.MethodPost, request.Method)
		require.Equal(t, "/v1/tenants/tenant/jobs/job/add_chapter", request.URL.Path)
		require.Empty(t, request.Header.Get("X-JobDB-Lease-Token"))
		require.Empty(t, request.Header.Get(commentInvocationHeader))
		var body runtimeapi.AppendInterludeRequest
		require.NoError(t, json.NewDecoder(request.Body).Decode(&body))
		require.EqualValues(t, jobdb.ChapterInterlude, body.Kind)
		require.NotNil(t, body.Anchor)
		require.Zero(t, *body.Anchor)
		require.NotNil(t, body.Attachments)
		require.Len(t, *body.Attachments, maxCommentArtifacts)
		require.Len(t, (*body.Attachments)[0].DataBase64, maxCommentArtifactBytes)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"stored"}`))}, nil
	})})
	require.NoError(t, err)
	uploads := make([]jobdb.ArtifactUpload, maxCommentArtifacts)
	uploads[0] = upload(maxCommentArtifactBytes)
	for index := 1; index < len(uploads); index++ {
		uploads[index] = upload(0)
	}
	result, err := appendTestInterlude(t, runtime, uploads)
	require.NoError(t, err)
	require.Equal(t, "stored", result.Interlude.ID)
	for _, body := range tracked {
		require.True(t, body.closed)
	}
	_, err = appendTestInterlude(t, runtime, append(uploads, upload(0)))
	require.ErrorIs(t, err, jobdb.ErrInvalidInterlude)
	_, err = appendTestInterlude(t, runtime, []jobdb.ArtifactUpload{upload(maxCommentArtifactBytes - 1), upload(2)})
	require.ErrorIs(t, err, jobdb.ErrInvalidInterlude)
	require.Equal(t, 1, sent)
}

func TestCommentArtifactUploadFailures(t *testing.T) {
	cause := errors.New("fixture failure")
	runtime, err := New("http://jobdb.invalid", &http.Client{Transport: infrastructureTransport(func(*http.Request) (*http.Response, error) {
		t.Error("invalid attachment reached transport")
		return nil, cause
	})})
	require.NoError(t, err)
	for _, test := range []struct {
		name     string
		body     io.Reader
		closeErr error
		size     int64
	}{
		{"short", strings.NewReader("x"), nil, 2}, {"long", strings.NewReader("xx"), nil, 1},
		{"read", failingCommentReader{cause}, nil, 1}, {"close", strings.NewReader("x"), cause, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := &trackedCommentBody{Reader: test.body, closeErr: test.closeErr}
			_, err := appendTestInterlude(t, runtime, []jobdb.ArtifactUpload{{Size: test.size, Open: func() (io.ReadCloser, error) { return body, nil }}})
			require.ErrorIs(t, err, jobdb.ErrInvalidInterlude)
			require.True(t, body.closed)
		})
	}
	_, err = appendTestInterlude(t, runtime, []jobdb.ArtifactUpload{{Size: 1, Open: func() (io.ReadCloser, error) { return nil, cause }}})
	require.ErrorIs(t, err, cause)
}

func TestCommentArtifactDownloadBoundsAndIndependentOpens(t *testing.T) {
	for _, test := range []struct {
		name    string
		reader  io.Reader
		length  int64
		size    int64
		success bool
	}{
		{"exact limit", io.LimitReader(commentZeroes{}, maxCommentArtifactBytes), maxCommentArtifactBytes, maxCommentArtifactBytes, true},
		{"one over", commentZeroes{}, -1, maxCommentArtifactBytes + 1, false},
		{"length mismatch", strings.NewReader("ok"), 3, 2, false},
		{"read failure", failingCommentReader{errors.New("read")}, -1, 0, false},
		{"bytes", strings.NewReader("ok"), 2, 2, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := &trackedCommentBody{Reader: test.reader}
			runtime, err := New("http://jobdb.invalid", &http.Client{Transport: infrastructureTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: body, ContentLength: test.length}, nil
			})})
			require.NoError(t, err)
			reader, err := runtime.OpenInterludeArtifact(t.Context(), jobdb.OpenInterludeArtifactRequest{Name: "fixture", GetInterludeRequest: jobdb.GetInterludeRequest{InterludeRead: jobdb.InterludeRead{JobKey: jobdb.JobKey{TenantId: "tenant", JobId: "job"}}, ID: "1"}})
			require.True(t, body.closed)
			if !test.success {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "fixture", reader.Name())
			require.Equal(t, test.size, reader.Size())
			first, err := reader.Open()
			require.NoError(t, err)
			second, err := reader.Open()
			require.NoError(t, err)
			prefix := make([]byte, 1)
			_, err = io.ReadFull(first, prefix)
			require.NoError(t, err)
			require.NoError(t, first.Close())
			if test.name == "bytes" {
				data, err := io.ReadAll(second)
				require.NoError(t, err)
				require.True(t, bytes.Equal([]byte("ok"), data))
			} else {
				size, err := io.Copy(io.Discard, second)
				require.NoError(t, err)
				require.Equal(t, test.size, size)
			}
			require.NoError(t, second.Close())
		})
	}
}

func TestCommentInvocationReplacementPublishesAfterReceipt(t *testing.T) {
	const initial = "62d0c438-5811-4674-8b31-375192cb9a5d"
	const replacement = "75fec812-b4aa-4fe6-be34-d22a546ac2af"
	pending := make(chan struct{})
	acknowledge := make(chan struct{})
	owner := jobdb.InterludeTaskAccess{JobKey: jobdb.JobKey{TenantId: "tenant", JobId: "job"}, LeaseID: "lease", LeaseToken: "token"}
	calls := make(chan string, 16)
	runtime, err := New("http://jobdb.invalid", &http.Client{Transport: infrastructureTransport(func(request *http.Request) (*http.Response, error) {
		id := request.Header.Get(commentInvocationHeader)
		calls <- request.Method + ":" + id
		response := &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}
		switch request.Method {
		case http.MethodPost:
			if len(calls) == 1 {
				response.Header.Set(commentInvocationHeader, initial)
				return response, nil
			}
			close(pending)
			select {
			case <-acknowledge:
			case <-request.Context().Done():
				return nil, request.Context().Err()
			}
			response.Header.Set(commentInvocationHeader, replacement)
		case http.MethodPatch:
			response.StatusCode = 403
			response.Body = io.NopCloser(strings.NewReader(`{"code":"lease_permission_denied"}`))
		}
		return response, nil
	})})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	bound, closeInvocation, err := runtime.OpenInterludeInvocation(ctx, owner, nil)
	require.NoError(t, err)
	defer closeInvocation()
	require.Equal(t, initial, commentinvocation.ID(bound))
	select {
	case <-pending:
	case <-ctx.Done():
		t.Fatal("replacement registration never started")
	}
	require.Empty(t, commentinvocation.ID(bound))
	close(acknowledge)
	require.Eventually(t, func() bool { return commentinvocation.ID(bound) == replacement }, time.Second, time.Millisecond)
	require.NoError(t, closeInvocation())
	close(calls)
	var observed []string
	for call := range calls {
		observed = append(observed, call)
	}
	require.Equal(t, []string{"POST:", "PATCH:" + initial, "DELETE:" + initial, "POST:", "DELETE:" + replacement}, observed)
}

func TestCommentInvocationDrainsLostInitialReceipt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lost := errors.New("lost registration receipt")
		var sentAt time.Time
		runtime, err := New("http://jobdb.invalid", &http.Client{Transport: infrastructureTransport(func(request *http.Request) (*http.Response, error) {
			require.Equal(t, http.MethodPost, request.Method)
			require.Empty(t, request.Header.Get(commentInvocationHeader))
			require.NotEmpty(t, request.Header.Get(commentInvocationSentAtHeader))
			sentAt = time.Now()
			return nil, lost
		})})
		require.NoError(t, err)
		owner := jobdb.InterludeTaskAccess{JobKey: jobdb.JobKey{TenantId: "tenant", JobId: "job"}, LeaseID: "lease", LeaseToken: "token"}
		bound, stop, err := runtime.OpenInterludeInvocation(t.Context(), owner, nil)
		require.ErrorIs(t, err, lost)
		require.Nil(t, bound)
		require.Nil(t, stop)
		require.GreaterOrEqual(t, time.Since(sentAt), commentInvocationTTL+commentInvocationSkew)
	})
}
