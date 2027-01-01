package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	client "github.com/colony-2/jobdb-client/pkg/jobdb/runtime/remote"
	"github.com/colony-2/jobdb-client/pkg/workflow"
	"github.com/colony-2/jobdb/pkg/jobdb"
	"github.com/colony-2/jobdb/pkg/jobdb/celltest"
	"github.com/colony-2/jobdb/pkg/jobdb/projectcatalog"
	server "github.com/colony-2/jobdb/pkg/jobdb/runtime/remote"
	"github.com/colony-2/jobdb/pkg/jobdb/runtime/toy"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (send roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return send(request)
}

func TestCombinedCLIWithLandedHTTPServer(t *testing.T) {
	catalog := &projectcatalog.Service{Store: &projectcatalog.MemoryStore{}}
	admin := func(context.Context) error { return nil }
	require.NoError(t, catalog.Install(jobdb.WithProjectAdministration(t.Context(), admin), projectcatalog.Installation{Manifest: projectcatalog.InstallationDigest([]byte("chapter contract test"))}))
	backend := toy.New(toy.WithProjects(catalog))
	handler := celltest.Handler(server.NewServer(backend))
	httpServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		handler.ServeHTTP(writer, request.WithContext(jobdb.WithProjectAdministration(request.Context(), admin)))
	}))
	defer httpServer.Close()
	root := combinedRoot()
	projectGroups := 0
	for _, cmd := range root.Commands() {
		if cmd.Name() == "project" {
			projectGroups++
		}
	}
	require.Equal(t, 1, projectGroups)
	for _, args := range [][]string{{"toy"}, {"sqlite"}, {"project", "installation", "inspect"}, {"project", "create"}, {"jobs", "get"}} {
		command, rest, err := root.Find(args)
		require.NoError(t, err)
		require.Empty(t, rest)
		require.Equal(t, args[len(args)-1], command.Name())
	}
	run := func(args ...string) []byte {
		t.Helper()
		root := combinedRoot()
		var output bytes.Buffer
		root.SetOut(&output)
		root.SetErr(io.Discard)
		root.SetArgs(append(args, "--url", httpServer.URL))
		require.NoError(t, root.ExecuteContext(t.Context()))
		return output.Bytes()
	}
	var created jobdb.Project
	require.NoError(t, json.Unmarshal(run("project", "create", "fixture", "--request-id", "test-create"), &created))
	require.NotEmpty(t, created.ID)
	require.Contains(t, string(run("project", "get", created.ID)), created.ID)
	job := newJob(t, backend, created.ID)
	require.Contains(t, string(run("jobs", "get", job.JobId, "--project", created.ID)), `"status"`)
}

func newJob(t *testing.T, backend jobdb.WorkflowRuntime, scope string) jobdb.JobKey {
	t.Helper()
	handle, err := celltest.Submit(backend, celltest.Context(t.Context()), jobdb.SubmitJobRequest{Job: jobdb.SubmitJob{
		Cell: "test", CellRepo: "example.test/test", TenantId: scope, JobType: "fixture", Data: jobdb.NewTaskDataOrPanic(1),
	}})
	require.NoError(t, err)
	return handle.JobKey
}

func TestLandedChapterContractHTTP(t *testing.T) {
	for _, scope := range []string{"tenants", "projects"} {
		t.Run(scope, func(t *testing.T) {
			ctx := t.Context()
			backend := toy.New(toy.WithProjects(celltest.UnrestrictedProjects{}))
			key := newJob(t, backend, "test")
			handler := celltest.Handler(server.NewServer(backend))
			appendPath := "/v1/" + scope + "/test/jobs/" + key.JobId + "/add_chapter"
			var loseReply atomic.Bool
			var allowWrite atomic.Bool
			httpServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				ctx := jobdb.WithInterludeWriteAuthorizer(request.Context(), func(_ context.Context, requested jobdb.JobKey) (string, error) {
					if allowWrite.Load() && requested == key {
						return "fixture-writer", nil
					}
					return "", jobdb.ErrCellForbidden
				})
				handler.ServeHTTP(writer, request.WithContext(ctx))
			}))
			defer httpServer.Close()
			type exchange struct {
				route, token string
				body         map[string]json.RawMessage
				status       int
			}
			var exchangeMu sync.Mutex
			var exchanges []exchange
			drain := func() []exchange {
				exchangeMu.Lock()
				defer exchangeMu.Unlock()
				observed := exchanges
				exchanges = nil
				return observed
			}
			baseTransport := httpServer.Client().Transport
			httpClient := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
				observed := exchange{route: request.Method + " " + request.URL.EscapedPath(), token: request.Header.Get("X-JobDB-Lease-Token")}
				if request.Method == http.MethodPost && strings.Contains(request.URL.Path, "/leases/") && strings.HasSuffix(request.URL.Path, "/add_chapter") {
					body, err := io.ReadAll(request.Body)
					request.Body.Close()
					if err != nil {
						return nil, err
					}
					if err := json.Unmarshal(body, &observed.body); err != nil {
						return nil, err
					}
					request = request.Clone(request.Context())
					request.Body = io.NopCloser(bytes.NewReader(body))
				}
				response, err := baseTransport.RoundTrip(request)
				if response != nil {
					observed.status = response.StatusCode
				}
				exchangeMu.Lock()
				exchanges = append(exchanges, observed)
				exchangeMu.Unlock()
				if err == nil && observed.route == http.MethodPost+" "+appendPath && loseReply.Swap(false) {
					response.Body.Close()
					return nil, io.ErrUnexpectedEOF
				}
				return response, err
			})}
			construct := client.New
			if scope == "projects" {
				construct = client.NewProjectRuntime
			}
			runtime, err := construct(httpServer.URL, httpClient)
			require.NoError(t, err)
			lease, err := runtime.GetJobLease(ctx, jobdb.GetJobLeaseRequest{JobKey: key, WorkerID: "worker", Routes: []jobdb.Route{{JobType: "fixture"}}, LeaseDuration: time.Minute})
			require.NoError(t, err)
			require.NotNil(t, lease)
			token := lease.(interface{ LeaseToken() string }).LeaseToken()
			anchor := int64(0)
			interlude := jobdb.AppendChapterRequest{Kind: jobdb.ChapterInterlude, Interlude: &jobdb.AppendInterludeRequest{
				JobKey: key, Anchor: &anchor, RetryKey: "first", Payload: []byte("note"), Audience: jobdb.InterludeInformTask,
				ArtifactUploads: []jobdb.ArtifactUpload{{Name: "note.txt", Size: 4, Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("note")), nil }}},
			}}
			drain()
			_, err = runtime.AppendChapter(ctx, jobdb.AppendChapterRequest{Interlude: interlude.Interlude})
			require.ErrorIs(t, err, jobdb.ErrInvalidChapterAppend)
			_, err = runtime.AppendChapter(ctx, jobdb.AppendChapterRequest{Kind: jobdb.ChapterInterlude, Interlude: &jobdb.AppendInterludeRequest{JobKey: key}})
			require.ErrorIs(t, err, jobdb.ErrInvalidChapterAppend)
			require.Empty(t, drain())
			_, err = runtime.AppendChapter(ctx, interlude)
			require.ErrorIs(t, err, jobdb.ErrCellForbidden)
			allowWrite.Store(true)
			oldPath := httpServer.URL + "/v2/" + scope + "/test/jobs/" + key.JobId + "/comments"
			old, err := http.NewRequestWithContext(ctx, http.MethodPost, oldPath, strings.NewReader(`{"kind":"interlude","anchor":0,"retryKey":"deleted"}`))
			require.NoError(t, err)
			direct := *httpServer.Client()
			direct.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			response, err := direct.Do(old)
			require.NoError(t, err)
			response.Body.Close()
			require.Equal(t, http.StatusMethodNotAllowed, response.StatusCode)
			require.Empty(t, response.Header.Get("Location"))
			read := jobdb.InterludeRead{JobKey: key}
			page, err := runtime.ListInterludes(ctx, jobdb.ListInterludesRequest{InterludeRead: read})
			require.NoError(t, err)
			require.Empty(t, page.Comments)
			drain()
			loseReply.Store(true)
			_, err = runtime.AppendChapter(ctx, interlude)
			require.ErrorIs(t, err, io.ErrUnexpectedEOF)
			require.Equal(t, []exchange{{route: http.MethodPost + " " + appendPath, status: http.StatusOK}}, drain())
			page, err = runtime.ListInterludes(ctx, jobdb.ListInterludesRequest{InterludeRead: read})
			require.NoError(t, err)
			require.Len(t, page.Comments, 1)
			receipt := page.Comments[0]
			require.Zero(t, receipt.Anchor)
			get := jobdb.GetInterludeRequest{InterludeRead: read, ID: receipt.ID}
			stored, err := runtime.GetInterlude(ctx, get)
			require.NoError(t, err)
			require.Equal(t, receipt, stored)
			artifact, err := runtime.OpenInterludeArtifact(ctx, jobdb.OpenInterludeArtifactRequest{GetInterludeRequest: get, Name: "note.txt"})
			require.NoError(t, err)
			file, err := artifact.Open()
			require.NoError(t, err)
			data, err := io.ReadAll(file)
			file.Close()
			require.NoError(t, err)
			require.Equal(t, "note", string(data))
			mixed, err := runtime.ListMixedChaptersV2(ctx, jobdb.ListMixedChaptersV2Request{JobKey: key})
			require.NoError(t, err)
			require.Len(t, mixed.Items, 2)
			require.Equal(t, receipt.ID, mixed.Items[1].Interlude.ID)
			assertTaskProjection(t, runtime, lease, token, receipt, interlude)
			leaseRoute := http.MethodPost + " " + strings.TrimSuffix(appendPath, "/add_chapter") + "/leases/" + lease.LeaseID() + "/add_chapter"
			checkNumbered := func(kind jobdb.ChapterKind, token string, accepted bool) {
				t.Helper()
				requests := drain()
				require.Len(t, requests, 1)
				request := requests[0]
				require.Equal(t, leaseRoute, request.route)
				require.True(t, request.token == token, "lease request used the wrong token")
				if kind == jobdb.ChapterNumbered {
					require.JSONEq(t, `"numbered"`, string(request.body["kind"]))
				} else {
					require.NotContains(t, request.body, "kind")
				}
				if accepted {
					require.Equal(t, http.StatusNoContent, request.status)
				} else {
					require.Equal(t, http.StatusConflict, request.status)
				}
			}
			drain()
			for index, kind := range []jobdb.ChapterKind{"legacy", "", jobdb.ChapterNumbered} {
				ordinal := int64(index + 1)
				put := jobdb.PutChapterRequest{LeaseID: lease.LeaseID(), LeaseToken: token, Ref: jobdb.ChapterRef{JobKey: key, Ordinal: ordinal}, Chapter: jobdb.Chapter{
					Ordinal: ordinal, TaskType: "task", CreatedAt: time.Now(), Body: jobdb.TaskAttemptOutcomeChapter{Outcome: jobdb.ApplicationOutputOutcome{Output: jobdb.ApplicationOutputBytes{Data: []byte(`0`)}}},
				}}
				if kind == "legacy" {
					require.NoError(t, runtime.PutChapter(ctx, put))
				} else {
					invalid := put
					invalid.LeaseToken = "invalid-lease-token"
					result, err := runtime.AppendChapter(ctx, jobdb.AppendChapterRequest{Kind: kind, Numbered: &invalid})
					require.ErrorIs(t, err, jobdb.ErrExecutionLeaseLost)
					require.Nil(t, result.Interlude)
					checkNumbered(kind, invalid.LeaseToken, false)
					_, err = runtime.GetChapter(ctx, put.Ref)
					require.ErrorIs(t, err, jobdb.ErrChapterNotFound)
					drain()
					result, err = runtime.AppendChapter(ctx, jobdb.AppendChapterRequest{Kind: kind, Numbered: &put})
					require.NoError(t, err)
					require.Nil(t, result.Interlude)
				}
				checkNumbered(kind, token, true)
			}
			pinned, err := runtime.ListMixedChaptersV2(ctx, jobdb.ListMixedChaptersV2Request{JobKey: key, Snapshot: &mixed.Snapshot})
			require.NoError(t, err)
			require.Equal(t, mixed, pinned)
			numbered, err := runtime.ListChapters(ctx, jobdb.ListChaptersRequest{JobKey: key})
			require.NoError(t, err)
			require.Len(t, numbered, 4)
			chapter, err := runtime.GetChapter(ctx, jobdb.ChapterRef{JobKey: key, Ordinal: 1})
			require.NoError(t, err)
			require.EqualValues(t, 1, chapter.Ordinal)
			fresh := *interlude.Interlude
			fresh.RetryKey = "fresh"
			_, err = runtime.AppendChapter(ctx, jobdb.AppendChapterRequest{Kind: jobdb.ChapterInterlude, Interlude: &fresh})
			require.ErrorIs(t, err, jobdb.ErrInterludeStaleAnchor)
			require.NoError(t, backend.CancelJob(celltest.Context(ctx), jobdb.CancelJobRequest{JobKey: key}))
			retried, err := runtime.AppendChapter(ctx, interlude)
			require.NoError(t, err)
			require.Equal(t, receipt, *retried.Interlude)
			conflict := *interlude.Interlude
			conflict.Payload = []byte("different")
			_, err = runtime.AppendChapter(ctx, jobdb.AppendChapterRequest{Kind: jobdb.ChapterInterlude, Interlude: &conflict})
			require.ErrorIs(t, err, jobdb.ErrInterludeRetryConflict)
			tail := int64(3)
			fresh.Anchor = &tail
			_, err = runtime.AppendChapter(ctx, jobdb.AppendChapterRequest{Kind: jobdb.ChapterInterlude, Interlude: &fresh})
			require.ErrorIs(t, err, jobdb.ErrInterludeJobTerminal)
			restarted, err := runtime.SubmitRestartJob(ctx, jobdb.SubmitRestartJobRequest{Job: jobdb.SubmitRestartJob{Cell: "test", PriorJobKey: key, LastStepToKeep: 1}})
			require.NoError(t, err)
			cloned, err := runtime.ListMixedChaptersV2(ctx, jobdb.ListMixedChaptersV2Request{JobKey: restarted.JobKey})
			require.NoError(t, err)
			require.Len(t, cloned.Items, 2)
			require.Nil(t, cloned.Items[1].Interlude)
		})
	}
}

func assertTaskProjection(t *testing.T, runtime *client.Runtime, lease jobdb.ExecutionLease, token string, receipt jobdb.Interlude, template jobdb.AppendChapterRequest) {
	t.Helper()
	access := jobdb.InterludeTaskAccess{JobKey: lease.Job().JobKey, LeaseID: lease.LeaseID(), WorkerID: "worker", LeaseToken: token}
	bound, closeInvocation, err := runtime.OpenInterludeInvocation(t.Context(), access, func() string { return token })
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, closeInvocation()) })
	snapshot, err := runtime.InterludeStartup(bound, access)
	require.NoError(t, err)
	page, err := runtime.ListStartupInterludes(bound, access, snapshot, 0, 1)
	require.NoError(t, err)
	require.Equal(t, []jobdb.Interlude{receipt}, page.Comments)
	appendAudience := func(key string, audience jobdb.InterludeAudience) jobdb.Interlude {
		t.Helper()
		next := *template.Interlude
		next.RetryKey, next.Audience = key, audience
		result, err := runtime.AppendChapter(t.Context(), jobdb.AppendChapterRequest{Kind: jobdb.ChapterInterlude, Interlude: &next})
		require.NoError(t, err)
		return *result.Interlude
	}
	human := appendAudience("human", jobdb.InterludeHumanOnly)
	live := appendAudience("live", jobdb.InterludeInformTask)
	read := jobdb.InterludeRead{JobKey: access.JobKey, Task: &access}
	page, err = runtime.ListInterludes(bound, jobdb.ListInterludesRequest{InterludeRead: read, After: snapshot.Through, Limit: 1})
	require.NoError(t, err)
	require.Equal(t, []jobdb.Interlude{live}, page.Comments)
	_, err = runtime.GetInterlude(bound, jobdb.GetInterludeRequest{InterludeRead: read, ID: human.ID})
	require.ErrorIs(t, err, jobdb.ErrInterludeNotFound)
	require.NoError(t, closeInvocation())
	_, err = runtime.InterludeStartup(bound, access)
	require.ErrorIs(t, err, jobdb.ErrLeasePermissionDenied)
}

type interludeWorker struct {
	run func(workflow.TaskContext, workflow.TaskData) (workflow.TaskData, error)
}

func (worker interludeWorker) Name() string { return "listener" }
func (worker interludeWorker) Run(ctx workflow.TaskContext, data workflow.TaskData) (workflow.TaskData, error) {
	return worker.run(ctx, data)
}

func TestTaskInterludeListenerAndReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	backend := toy.New(toy.WithProjects(celltest.UnrestrictedProjects{}))
	key := newJob(t, backend, "workflow")
	handler := celltest.Handler(server.NewServer(backend))
	const startupCount = 101
	var readCalls, registrations, revocations atomic.Int32
	var initialToken atomic.Value
	var rotatedRead, rotatedRevoke atomic.Bool
	seenRenewedRead := make(chan struct{})
	var startupMu sync.Mutex
	var startupCursors []string
	httpServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if strings.Contains(request.URL.Path, "/comments") {
			readCalls.Add(1)
			token := request.Header.Get("X-JobDB-Lease-Token")
			initial, _ := initialToken.Load().(string)
			renewed := initial != "" && token != "" && token != initial
			switch {
			case strings.HasSuffix(request.URL.Path, "/invocation"):
				switch request.Method {
				case http.MethodPost:
					initialToken.Store(token)
					registrations.Add(1)
				case http.MethodDelete:
					rotatedRevoke.Store(renewed)
					revocations.Add(1)
				}
			case strings.HasSuffix(request.URL.Path, "/startup/comments"):
				startupMu.Lock()
				startupCursors = append(startupCursors, request.URL.Query().Get("after"))
				startupMu.Unlock()
			case strings.HasSuffix(request.URL.Path, "/comments") && renewed:
				if rotatedRead.CompareAndSwap(false, true) {
					close(seenRenewedRead)
				}
			}
		}
		handler.ServeHTTP(writer, request)
	}))
	defer httpServer.Close()
	runtime, err := client.New(httpServer.URL, httpServer.Client())
	require.NoError(t, err)
	appendNote := func(ctx context.Context, anchor int64, id string, audience jobdb.InterludeAudience) error {
		_, err := runtime.AppendChapter(ctx, jobdb.AppendChapterRequest{Kind: jobdb.ChapterInterlude, Interlude: &jobdb.AppendInterludeRequest{
			JobKey: key, Anchor: &anchor, RetryKey: id, Payload: []byte(id), Audience: audience,
		}})
		return err
	}
	for index := 1; index <= startupCount; index++ {
		require.NoError(t, appendNote(ctx, 0, fmt.Sprintf("startup-%d", index), jobdb.InterludeInformTask))
	}
	var runs atomic.Int32
	task := interludeWorker{run: func(task workflow.TaskContext, data workflow.TaskData) (workflow.TaskData, error) {
		runs.Add(1)
		subscription, err := task.StartInterludes(task.Context())
		if err != nil {
			return nil, err
		}
		if len(subscription.Startup) != startupCount {
			return nil, fmt.Errorf("got %d startup interludes, want %d", len(subscription.Startup), startupCount)
		}
		for index, entry := range subscription.Startup {
			if entry.Sequence != int64(index+1) || string(entry.Payload) != fmt.Sprintf("startup-%d", index+1) {
				return nil, fmt.Errorf("unexpected startup interlude at index %d: %v", index, entry)
			}
		}
		delivered := make(chan string, 2)
		stop, err := subscription.Listen(task.Context(), func(_ context.Context, value jobdb.Interlude) error {
			delivered <- string(value.Payload)
			return nil
		})
		if err != nil {
			return nil, err
		}
		defer stop()
		select {
		case <-seenRenewedRead:
		case <-task.Context().Done():
			return nil, fmt.Errorf("no live read used a renewed lease token: %w", task.Context().Err())
		}
		chapters, err := runtime.ListChapters(task.Context(), jobdb.ListChaptersRequest{JobKey: key})
		if err != nil {
			return nil, err
		}
		tail := chapters[len(chapters)-1].Ordinal
		if err := appendNote(task.Context(), tail, "hidden", jobdb.InterludeHumanOnly); err != nil {
			return nil, err
		}
		if err := appendNote(task.Context(), tail, "live", jobdb.InterludeInformTask); err != nil {
			return nil, err
		}
		select {
		case value := <-delivered:
			if value != "live" {
				return nil, fmt.Errorf("unexpected live interlude: %s", value)
			}
			return data, nil
		case <-task.Context().Done():
			return nil, task.Context().Err()
		}
	}}
	job := workflow.ExecutionWorker{JobType: "fixture", Execute: func(exec workflow.ExecutionContext, input workflow.JobData) (workflow.JobData, error) {
		return exec.DoTask(workflow.TaskCall{Site: "listener", TaskType: task.Name(), ContractVersion: 1, Command: json.RawMessage(`{}`)}, func(context.Context) (workflow.TaskData, error) { return input, nil })
	}}
	runnable, err := workflow.GetJobForRun(ctx, runtime, workflow.GetJobForRunRequest{JobKey: key, JobWorker: job, TaskWorkers: []workflow.TaskWorker{task}, LeaseDuration: 3 * time.Second})
	require.NoError(t, err)
	outcome, err := runnable.Run(nil)
	require.NoError(t, err)
	require.Equal(t, workflow.JobRunCompleted, outcome.Status, "%+v", outcome)
	require.EqualValues(t, 1, runs.Load())
	require.EqualValues(t, 1, registrations.Load())
	require.EqualValues(t, 1, revocations.Load())
	require.True(t, rotatedRevoke.Load(), "invocation revocation must use the renewed lease token")
	startupMu.Lock()
	cursors := append([]string(nil), startupCursors...)
	startupMu.Unlock()
	require.Equal(t, []string{"0", "100"}, cursors)
	beforeReplay := readCalls.Load()
	engine, err := workflow.NewEngineBuilder().WithRuntime(runtime).WithWorkerTenantId(key.TenantId).PlusWorkers(job, task).BuildEngine()
	require.NoError(t, err)
	_, err = engine.ReplayJobRun(ctx, workflow.ReplayRunRequest{JobKey: key})
	require.NoError(t, err)
	require.EqualValues(t, 1, runs.Load())
	require.Equal(t, beforeReplay, readCalls.Load())
}
