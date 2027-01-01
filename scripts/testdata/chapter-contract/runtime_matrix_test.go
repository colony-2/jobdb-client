package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	client "github.com/colony-2/jobdb-client/pkg/jobdb/runtime/remote"
	"github.com/colony-2/jobdb-client/pkg/workflow"
	"github.com/colony-2/jobdb/pkg/jobdb"
	"github.com/colony-2/jobdb/pkg/jobdb/celltest"
	server "github.com/colony-2/jobdb/pkg/jobdb/runtime/remote"
	"github.com/colony-2/jobdb/pkg/jobdb/runtime/sqlite"
	"github.com/colony-2/jobdb/pkg/jobdb/runtime/toy"
	"github.com/stretchr/testify/require"
)

func TestPairedRuntimeRoundTrip(t *testing.T) {
	for _, backendName := range []string{"toy", "sqlite"} {
		for _, transport := range []string{"embedded", "http"} {
			t.Run(backendName+"/"+transport, func(t *testing.T) {
				ctx := celltest.Context(t.Context())
				var backend jobdb.WorkflowRuntime
				switch backendName {
				case "toy":
					backend = toy.New(toy.WithProjects(celltest.UnrestrictedProjects{}))
				case "sqlite":
					runtime, err := sqlite.NewFromConfig(ctx, sqlite.Config{
						DBPath:   filepath.Join(t.TempDir(), "jobdb.db"),
						Projects: celltest.UnrestrictedProjects{},
					})
					require.NoError(t, err)
					t.Cleanup(func() { require.NoError(t, runtime.Close(context.Background())) })
					backend = runtime
				}

				var runtime jobdb.WorkflowRuntime = backend
				if transport == "http" {
					listener := httptest.NewServer(celltest.Handler(server.NewDevelopmentServer(backend)))
					defer listener.Close()
					remote, err := client.New(listener.URL, listener.Client())
					require.NoError(t, err)
					runtime = remote
				}
				key := newJob(t, runtime, "matrix")
				lease, err := runtime.GetJobLease(ctx, jobdb.GetJobLeaseRequest{
					JobKey: key, WorkerID: "worker", Routes: []jobdb.Route{{JobType: "fixture"}}, LeaseDuration: time.Minute,
				})
				require.NoError(t, err)
				require.NotNil(t, lease)
				require.Equal(t, key, lease.Job().JobKey)
				ref := jobdb.ChapterRef{JobKey: key, Ordinal: 1}
				var token string
				if transport == "http" {
					token = lease.(interface{ LeaseToken() string }).LeaseToken()
				}
				require.NoError(t, runtime.PutChapter(ctx, jobdb.PutChapterRequest{
					LeaseID: lease.LeaseID(), LeaseToken: token, Ref: ref,
					Chapter: jobdb.Chapter{
						Ordinal: ref.Ordinal, TaskType: "task", CreatedAt: time.Now(),
						Body: jobdb.TaskAttemptOutcomeChapter{Outcome: jobdb.ApplicationOutputOutcome{Output: jobdb.ApplicationOutputBytes{Data: []byte(`0`)}}},
					},
				}))
				chapter, err := runtime.GetChapter(ctx, ref)
				require.NoError(t, err)
				require.Equal(t, ref.Ordinal, chapter.Ordinal)
				require.Equal(t, "task", chapter.TaskType)

				checkWorkerSDK(t, ctx, runtime)
			})
		}
	}
}

func checkWorkerSDK(t *testing.T, ctx context.Context, runtime jobdb.WorkflowRuntime) {
	t.Helper()
	key := newJob(t, runtime, "matrix")
	anchor := int64(0)
	appender := runtime.(jobdb.ChapterAppender)
	for _, audience := range []jobdb.InterludeAudience{jobdb.InterludeHumanOnly, jobdb.InterludeInformTask} {
		_, err := appender.AppendChapter(ctx, jobdb.AppendChapterRequest{
			Kind: jobdb.ChapterInterlude,
			Interlude: &jobdb.AppendInterludeRequest{
				JobKey: key, Anchor: &anchor, RetryKey: string(audience), Payload: []byte(audience), Audience: audience,
			},
		})
		require.NoError(t, err)
	}
	want := workflow.NewTaskDataOrPanic("worker result")
	runs := 0
	task := interludeWorker{run: func(task workflow.TaskContext, _ workflow.TaskData) (workflow.TaskData, error) {
		runs++
		subscription, err := task.StartInterludes(task.Context())
		if err != nil {
			return nil, err
		}
		if len(subscription.Startup) != 1 || subscription.Startup[0].Audience != jobdb.InterludeInformTask {
			return nil, fmt.Errorf("unexpected startup delivery: %v", subscription.Startup)
		}
		page, err := task.ListInterludes(task.Context(), 0, nil, 10)
		if err != nil {
			return nil, err
		}
		if len(page.Comments) != 2 || page.Comments[0].Audience != jobdb.InterludeHumanOnly || page.Comments[1].Audience != jobdb.InterludeInformTask {
			return nil, fmt.Errorf("unexpected explicit interlude read: %v", page.Comments)
		}
		return want, nil
	}}
	worker := workflow.ExecutionWorker{JobType: "fixture", Execute: func(exec workflow.ExecutionContext, input workflow.JobData) (workflow.JobData, error) {
		return exec.DoTask(workflow.TaskCall{
			Site: "matrix-task", TaskType: task.Name(), ContractVersion: 1, Command: json.RawMessage(`{}`),
		}, func(context.Context) (workflow.TaskData, error) { return input, nil })
	}}
	runnable, err := workflow.GetJobForRun(ctx, runtime, workflow.GetJobForRunRequest{
		JobKey: key, JobWorker: worker, TaskWorkers: []workflow.TaskWorker{task}, LeaseDuration: time.Minute,
	})
	require.NoError(t, err)
	outcome, err := runnable.Run(nil)
	require.NoError(t, err)
	require.True(t, outcome.LeaseAcquired)
	require.Equal(t, workflow.JobRunCompleted, outcome.Status, "%+v", outcome)
	require.JSONEq(t, string(want.GetDataOrPanic()), string(outcome.Output.GetDataOrPanic()))
	require.Equal(t, 1, runs)

	engine, err := workflow.NewEngineBuilder().WithRuntime(runtime).WithWorkerTenantId(key.TenantId).PlusWorkers(worker, task).BuildEngine()
	require.NoError(t, err)
	replayed, err := engine.ReplayJobRun(ctx, workflow.ReplayRunRequest{JobKey: key})
	require.NoError(t, err)
	require.JSONEq(t, string(want.GetDataOrPanic()), string(replayed.GetDataOrPanic()))
	require.Equal(t, 1, runs, "replay must not run the task again")
}
