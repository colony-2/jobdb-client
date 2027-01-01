package main

import (
	"bytes"
	"context"
	"encoding/base64"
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
	"gopkg.in/macaroon.v2"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (send roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return send(request)
}

func checkInterludeRequest(request *http.Request) error {
	if strings.HasSuffix(request.URL.Path, "/comments/invocation") ||
		len(request.Header.Values("X-JobDB-Comment-Invocation")) > 0 ||
		len(request.Header.Values("X-JobDB-Comment-Invocation-Sent-At-Ns")) > 0 {
		return fmt.Errorf("retired comment invocation protocol on %s %s", request.Method, request.URL.Path)
	}
	return nil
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
			var retiredCalls atomic.Int32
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
				if err := checkInterludeRequest(request); err != nil {
					retiredCalls.Add(1)
					return nil, err
				}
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
			legacyOrdinal := assertInterludeReaders(t, runtime, lease, token, receipt, interlude)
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
			chapter, err = runtime.GetChapter(ctx, jobdb.ChapterRef{JobKey: key, Ordinal: 1, LeaseID: lease.LeaseID(), LeaseToken: legacyOrdinal})
			require.NoError(t, err)
			require.EqualValues(t, 1, chapter.Ordinal)
			t.Run("legacy delegation deadline", func(t *testing.T) {
				assertLegacyDelegationDeadline(t, runtime, lease)
			})
			require.NoError(t, lease.Reschedule(ctx, jobdb.RescheduleExecutionRequest{NextRoute: lease.Route()}))
			newLease, err := runtime.GetJobLease(ctx, jobdb.GetJobLeaseRequest{JobKey: key, WorkerID: "replacement-worker", Routes: []jobdb.Route{{JobType: "fixture"}}, LeaseDuration: time.Minute})
			require.NoError(t, err)
			require.NotNil(t, newLease)
			require.NotEqual(t, lease.LeaseID(), newLease.LeaseID())
			_, err = runtime.ListInterludes(ctx, jobdb.ListInterludesRequest{InterludeRead: leasedInterludeRead(lease, token)})
			require.ErrorIs(t, err, jobdb.ErrExecutionLeaseLost)
			_, err = runtime.ListInterludes(ctx, jobdb.ListInterludesRequest{InterludeRead: leasedInterludeRead(newLease, leaseToken(newLease))})
			require.NoError(t, err)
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
			require.Zero(t, retiredCalls.Load())
		})
	}
}

func leaseToken(lease jobdb.ExecutionLease) string {
	return lease.(interface{ LeaseToken() string }).LeaseToken()
}

func leasedInterludeRead(lease jobdb.ExecutionLease, token string) jobdb.InterludeRead {
	key := lease.Job().JobKey
	return jobdb.InterludeRead{JobKey: key, Task: &jobdb.InterludeTaskAccess{JobKey: key, LeaseID: lease.LeaseID(), LeaseToken: token}}
}

func legacyInterludeGrant(t *testing.T, ownerToken string, permissions jobdb.DelegationPermissions, notAfter *time.Time) string {
	t.Helper()
	parts := strings.Split(ownerToken, ".")
	require.Len(t, parts, 3)
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)
	var owner struct{ Grant string }
	require.NoError(t, json.Unmarshal(raw, &owner))
	const grantPrefix = "jdb-m2."
	require.True(t, strings.HasPrefix(owner.Grant, grantPrefix), "expected a fixture delegation root")
	raw, err = base64.RawURLEncoding.DecodeString(strings.TrimPrefix(owner.Grant, grantPrefix))
	require.NoError(t, err)
	var grant macaroon.Macaroon
	require.NoError(t, grant.UnmarshalBinary(raw))
	permissions.ReadComments = true
	step, err := json.Marshal(struct {
		Kind              string                      `json:"kind"`
		Version           int                         `json:"version"`
		ID                string                      `json:"id"`
		Permissions       jobdb.DelegationPermissions `json:"permissions"`
		NotAfter          *time.Time                  `json:"notAfter,omitempty"`
		CommentInvocation string                      `json:"commentInvocation"`
	}{
		Kind: "restrict", Version: 1, ID: "legacy-fixture", Permissions: permissions,
		NotAfter: notAfter, CommentInvocation: "f9328c5c-6c98-4c34-b6e3-2896d9c529cc",
	})
	require.NoError(t, err)
	require.NoError(t, grant.AddFirstPartyCaveat(step))
	raw, err = grant.MarshalBinary()
	require.NoError(t, err)
	return grantPrefix + base64.RawURLEncoding.EncodeToString(raw)
}

type fixtureDelegatedLease struct {
	jobdb.ExecutionLease
	token string
}

func (lease fixtureDelegatedLease) LeaseToken() string { return lease.token }

func assertLegacyDelegationDeadline(t *testing.T, runtime *client.Runtime, owner jobdb.ExecutionLease) {
	t.Helper()
	ctx := t.Context()
	deadline := time.Now().UTC().Add(30 * time.Second)
	ordinal := jobdb.DelegationPermissions{Read: &jobdb.DelegationChapters{Ordinals: []int64{1}}}
	legacyToken := legacyInterludeGrant(t, leaseToken(owner), ordinal, &deadline)
	capability, err := client.ExportLease(fixtureDelegatedLease{ExecutionLease: owner, token: legacyToken})
	require.NoError(t, err)
	parent, err := runtime.ImportLease(ctx, capability)
	require.NoError(t, err)

	request := jobdb.CreateDelegationRequest{Permissions: ordinal}
	request.Permissions.ReadComments = true
	child, err := runtime.CreateDelegation(ctx, parent, request)
	require.NoError(t, err)
	info := child.(interface{ Delegation() *jobdb.DelegationInfo }).Delegation()
	require.Equal(t, ordinal, info.Permissions)
	require.Equal(t, &deadline, info.NotAfter)
	capability, err = client.ExportLease(child)
	require.NoError(t, err)
	imported, err := runtime.ImportLease(ctx, capability)
	require.NoError(t, err)
	confirmed := imported.(interface{ Delegation() *jobdb.DelegationInfo }).Delegation()
	require.Equal(t, info, confirmed)
	read := leasedInterludeRead(imported, leaseToken(imported))
	chapter, err := runtime.GetChapter(ctx, jobdb.ChapterRef{JobKey: read.JobKey, LeaseID: read.Task.LeaseID, LeaseToken: read.Task.LeaseToken, Ordinal: 1})
	require.NoError(t, err)
	require.EqualValues(t, 1, chapter.Ordinal)
	_, err = runtime.ListInterludes(ctx, jobdb.ListInterludesRequest{InterludeRead: read})
	require.ErrorIs(t, err, jobdb.ErrLeasePermissionDenied)

	later := deadline.Add(time.Second)
	_, err = runtime.CreateDelegation(ctx, parent, jobdb.CreateDelegationRequest{Permissions: ordinal, NotAfter: &later})
	require.ErrorIs(t, err, jobdb.ErrLeasePermissionDenied)
	_, err = runtime.CreateDelegation(ctx, parent, jobdb.CreateDelegationRequest{Permissions: jobdb.DelegationPermissions{Read: &jobdb.DelegationChapters{Any: true}}})
	require.ErrorIs(t, err, jobdb.ErrLeasePermissionDenied)
}

func assertInterludeReaders(t *testing.T, runtime *client.Runtime, lease jobdb.ExecutionLease, token string, receipt jobdb.Interlude, template jobdb.AppendChapterRequest) string {
	t.Helper()
	ctx := t.Context()
	read := leasedInterludeRead(lease, token)
	snapshot, err := runtime.InterludeStartup(ctx, *read.Task)
	require.NoError(t, err)
	next := *template.Interlude
	next.RetryKey, next.Audience = "human", jobdb.InterludeHumanOnly
	human, err := runtime.AppendChapter(ctx, jobdb.AppendChapterRequest{Kind: jobdb.ChapterInterlude, Interlude: &next})
	require.NoError(t, err)
	page, err := runtime.ListStartupInterludes(ctx, *read.Task, snapshot, 0, 10)
	require.NoError(t, err)
	require.Equal(t, []jobdb.Interlude{receipt}, page.Comments)
	any := jobdb.DelegationPermissions{Read: &jobdb.DelegationChapters{Any: true}}
	ordinal := jobdb.DelegationPermissions{Read: &jobdb.DelegationChapters{Ordinals: []int64{1}}}
	grant := func(permissions jobdb.DelegationPermissions) string {
		t.Helper()
		permissions.ReadComments = true
		delegate, err := runtime.CreateDelegation(ctx, lease, jobdb.CreateDelegationRequest{Permissions: permissions})
		require.NoError(t, err)
		permissions.ReadComments = false
		require.Equal(t, permissions, delegate.(interface{ Delegation() *jobdb.DelegationInfo }).Delegation().Permissions)
		return leaseToken(delegate)
	}
	for _, credential := range []jobdb.InterludeRead{{JobKey: read.JobKey}, read, leasedInterludeRead(lease, grant(any)), leasedInterludeRead(lease, legacyInterludeGrant(t, token, any, nil))} {
		page, err := runtime.ListInterludes(ctx, jobdb.ListInterludesRequest{InterludeRead: credential})
		require.NoError(t, err)
		require.Equal(t, []jobdb.Interlude{receipt, *human.Interlude}, page.Comments)
		for _, entry := range page.Comments {
			get := jobdb.GetInterludeRequest{InterludeRead: credential, ID: entry.ID}
			item, err := runtime.GetInterlude(ctx, get)
			require.NoError(t, err)
			require.Equal(t, entry, item)
			artifact, err := runtime.OpenInterludeArtifact(ctx, jobdb.OpenInterludeArtifactRequest{GetInterludeRequest: get, Name: "note.txt"})
			require.NoError(t, err)
			file, err := artifact.Open()
			require.NoError(t, err)
			data, err := io.ReadAll(file)
			require.NoError(t, file.Close())
			require.NoError(t, err)
			require.Equal(t, "note", string(data))
		}
	}
	legacyOrdinal := legacyInterludeGrant(t, token, ordinal, nil)
	for _, denied := range []string{grant(ordinal), grant(jobdb.DelegationPermissions{Read: &jobdb.DelegationChapters{Ranges: []jobdb.DelegationOrdinalRange{{Start: 0, End: 2}}}}), grant(jobdb.DelegationPermissions{}), legacyOrdinal, legacyInterludeGrant(t, token, jobdb.DelegationPermissions{}, nil)} {
		credential := leasedInterludeRead(lease, denied)
		_, err := runtime.ListInterludes(ctx, jobdb.ListInterludesRequest{InterludeRead: credential})
		require.ErrorIs(t, err, jobdb.ErrLeasePermissionDenied)
		get := jobdb.GetInterludeRequest{InterludeRead: credential, ID: receipt.ID}
		_, err = runtime.GetInterlude(ctx, get)
		require.ErrorIs(t, err, jobdb.ErrLeasePermissionDenied)
		_, err = runtime.OpenInterludeArtifact(ctx, jobdb.OpenInterludeArtifactRequest{GetInterludeRequest: get, Name: "note.txt"})
		require.ErrorIs(t, err, jobdb.ErrLeasePermissionDenied)
	}
	return legacyOrdinal
}

type interludeWorker struct {
	run func(workflow.TaskContext, workflow.TaskData) (workflow.TaskData, error)
}

func (worker interludeWorker) Name() string { return "listener" }
func (worker interludeWorker) Run(ctx workflow.TaskContext, data workflow.TaskData) (workflow.TaskData, error) {
	return worker.run(ctx, data)
}

func TestTaskInterludeListenerAndReplay(t *testing.T) {
	for _, scope := range []string{"tenants", "projects"} {
		t.Run(scope, func(t *testing.T) { testTaskInterludeListenerAndReplay(t, scope) })
	}
}

func testTaskInterludeListenerAndReplay(t *testing.T, scope string) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	backend := toy.New(toy.WithProjects(celltest.UnrestrictedProjects{}))
	key := newJob(t, backend, "workflow")
	handler := celltest.Handler(server.NewServer(backend))
	const hiddenCount = 101
	var readCalls, retiredCalls atomic.Int32
	var initialAccess, renewedAccess atomic.Pointer[jobdb.InterludeTaskAccess]
	seenRenewedRead := make(chan struct{})
	seenLiveFrontier := make(chan struct{})
	var reachedLiveFrontier atomic.Bool
	var startupMu sync.Mutex
	var startupCursors []string
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()
	var appendAcrossStartup func(context.Context) error
	base := httpServer.Client().Transport
	httpClient := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if err := checkInterludeRequest(request); err != nil {
			retiredCalls.Add(1)
			return nil, err
		}
		path := request.URL.Path
		if strings.Contains(path, "/comments") {
			readCalls.Add(1)
			parts := strings.Split(path, "/")
			if len(parts) < 9 || parts[2] != scope || parts[6] != "leases" {
				return nil, fmt.Errorf("expected lease-scoped %s read, got %s", scope, path)
			}
			access := &jobdb.InterludeTaskAccess{JobKey: key, LeaseID: parts[7], LeaseToken: request.Header.Get("X-JobDB-Lease-Token")}
			switch {
			case strings.HasSuffix(path, "/comments/startup"):
				initialAccess.Store(access)
			case strings.HasSuffix(path, "/startup/comments"):
				after := request.URL.Query().Get("after")
				startupMu.Lock()
				startupCursors = append(startupCursors, after)
				startupMu.Unlock()
				if after == "0" {
					if err := appendAcrossStartup(request.Context()); err != nil {
						return nil, err
					}
				}
			case strings.HasSuffix(path, "/comments"):
				if initial := initialAccess.Load(); initial != nil && access.LeaseToken != "" && access.LeaseToken != initial.LeaseToken {
					if renewedAccess.Swap(access) == nil {
						close(seenRenewedRead)
					}
				}
				if request.URL.Query().Get("after") == fmt.Sprint(2*hiddenCount+3) && reachedLiveFrontier.CompareAndSwap(false, true) {
					close(seenLiveFrontier)
				}
			}
		}
		return base.RoundTrip(request)
	})}
	construct := client.New
	if scope == "projects" {
		construct = client.NewProjectRuntime
	}
	runtime, err := construct(httpServer.URL, httpClient)
	require.NoError(t, err)
	appendNote := func(ctx context.Context, anchor int64, id string, audience jobdb.InterludeAudience) error {
		_, err := runtime.AppendChapter(ctx, jobdb.AppendChapterRequest{Kind: jobdb.ChapterInterlude, Interlude: &jobdb.AppendInterludeRequest{
			JobKey: key, Anchor: &anchor, RetryKey: id, Payload: []byte(id), Audience: audience,
			ArtifactUploads: []jobdb.ArtifactUpload{{Name: id + ".txt", Size: int64(len(id)), Open: func() (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader(id)), nil
			}}},
		}})
		return err
	}
	for index := 0; index < hiddenCount-1; index++ {
		require.NoError(t, appendNote(ctx, 0, fmt.Sprintf("hidden-startup-%d", index), jobdb.InterludeHumanOnly))
	}
	require.NoError(t, appendNote(ctx, 0, "startup", jobdb.InterludeInformTask))
	require.NoError(t, appendNote(ctx, 0, "hidden-startup-tail", jobdb.InterludeHumanOnly))
	currentTail := func(ctx context.Context) (int64, error) {
		chapters, err := runtime.ListChapters(ctx, jobdb.ListChaptersRequest{JobKey: key})
		if err != nil {
			return 0, err
		}
		return chapters[len(chapters)-1].Ordinal, nil
	}
	appendAcrossStartup = func(ctx context.Context) error {
		tail, err := currentTail(ctx)
		if err != nil {
			return err
		}
		for index := 0; index < hiddenCount; index++ {
			if err := appendNote(ctx, tail, fmt.Sprintf("hidden-boundary-%d", index), jobdb.InterludeHumanOnly); err != nil {
				return err
			}
		}
		return appendNote(ctx, tail, "boundary", jobdb.InterludeInformTask)
	}
	var runs atomic.Int32
	listenerCtx, cancelListener := context.WithCancel(context.Background())
	defer cancelListener()
	listenerCall := make(chan context.Context, 1)
	var listenerChecked atomic.Bool
	waitForStop := func(call context.Context) error {
		select {
		case <-call.Done():
			return nil
		case <-ctx.Done():
			return fmt.Errorf("listener context survived cancellation: %w", ctx.Err())
		}
	}
	task := interludeWorker{run: func(task workflow.TaskContext, data workflow.TaskData) (workflow.TaskData, error) {
		runs.Add(1)
		subscription, err := task.StartInterludes(task.Context())
		if err != nil {
			return nil, err
		}
		if subscription.Snapshot.Through != hiddenCount+1 || len(subscription.Startup) != 1 {
			return nil, fmt.Errorf("got startup snapshot %v and %d interludes", subscription.Snapshot, len(subscription.Startup))
		}
		checkFile := func(entry jobdb.Interlude, name string, sequence int64) error {
			if entry.Sequence != sequence || entry.Audience != jobdb.InterludeInformTask || string(entry.Payload) != name || len(entry.Artifacts) != 1 || entry.Artifacts[0].Name != name+".txt" {
				return fmt.Errorf("unexpected automatic interlude: %v, wanted %s at %d", entry, name, sequence)
			}
			artifact, err := task.OpenInterludeArtifact(task.Context(), entry.ID, name+".txt")
			if err != nil {
				return err
			}
			file, err := artifact.Open()
			if err != nil {
				return err
			}
			defer file.Close()
			content, err := io.ReadAll(file)
			if err == nil && string(content) != name {
				return fmt.Errorf("unexpected artifact content: %q", content)
			}
			return err
		}
		if err := checkFile(subscription.Startup[0], "startup", hiddenCount); err != nil {
			return nil, err
		}
		type delivery struct {
			ctx   context.Context
			entry jobdb.Interlude
		}
		delivered := make(chan delivery, 2)
		_, err = subscription.Listen(listenerCtx, func(ctx context.Context, value jobdb.Interlude) error {
			select {
			case delivered <- delivery{ctx, value}:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		if err != nil {
			return nil, err
		}
		var call context.Context
		next := func(name string, sequence int64) error {
			select {
			case value := <-delivered:
				call = value.ctx
				return checkFile(value.entry, name, sequence)
			case <-task.Context().Done():
				return task.Context().Err()
			}
		}
		if err := next("boundary", 2*hiddenCount+2); err != nil {
			return nil, err
		}
		select {
		case <-seenRenewedRead:
		case <-task.Context().Done():
			return nil, fmt.Errorf("no live read used a renewed lease token: %w", task.Context().Err())
		}
		tail, err := currentTail(task.Context())
		if err != nil {
			return nil, err
		}
		if err := appendNote(task.Context(), tail, "hidden", jobdb.InterludeHumanOnly); err != nil {
			return nil, err
		}
		select {
		case <-seenLiveFrontier:
		case <-task.Context().Done():
			return nil, fmt.Errorf("listener did not advance the exhausted all-filtered frontier: %w", task.Context().Err())
		}
		if err := appendNote(task.Context(), tail, "live", jobdb.InterludeInformTask); err != nil {
			return nil, err
		}
		if err := next("live", 2*hiddenCount+4); err != nil {
			return nil, err
		}
		if scope == "tenants" {
			cancelListener()
			if err := waitForStop(call); err != nil {
				return nil, err
			}
		}
		listenerCall <- call
		return data, nil
	}}
	job := workflow.ExecutionWorker{JobType: "fixture", Execute: func(exec workflow.ExecutionContext, input workflow.JobData) (workflow.JobData, error) {
		output, err := exec.DoTask(workflow.TaskCall{Site: "listener", TaskType: task.Name(), ContractVersion: 1, Command: json.RawMessage(`{}`)}, func(context.Context) (workflow.TaskData, error) { return input, nil })
		if err != nil {
			return nil, err
		}
		if !listenerChecked.Load() {
			select {
			case call := <-listenerCall:
				if err := waitForStop(call); err != nil {
					return nil, err
				}
			default:
				return nil, fmt.Errorf("task returned without testing listener cancellation")
			}
			listenerChecked.Store(true)
			access := renewedAccess.Load()
			_, err = runtime.ListInterludes(ctx, jobdb.ListInterludesRequest{InterludeRead: jobdb.InterludeRead{JobKey: key, Task: access}})
		}
		return output, err
	}}
	runnable, err := workflow.GetJobForRun(ctx, runtime, workflow.GetJobForRunRequest{JobKey: key, JobWorker: job, TaskWorkers: []workflow.TaskWorker{task}, LeaseDuration: 3 * time.Second})
	require.NoError(t, err)
	outcome, err := runnable.Run(nil)
	require.NoError(t, err)
	require.Equal(t, workflow.JobRunCompleted, outcome.Status, "%+v", outcome)
	require.EqualValues(t, 1, runs.Load())
	require.True(t, listenerChecked.Load())
	require.Zero(t, retiredCalls.Load())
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
