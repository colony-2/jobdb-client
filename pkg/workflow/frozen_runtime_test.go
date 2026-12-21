package workflow_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/colony-2/jobdb-client/pkg/jobdb"
	wf "github.com/colony-2/jobdb-client/pkg/workflow"
	"github.com/stretchr/testify/require"
)

type catchFrozenRuntime struct {
	jobdb.WorkflowRuntime
	chapters []jobdb.Chapter
	err      error
}

func (runtime catchFrozenRuntime) ListChapters(context.Context, jobdb.ListChaptersRequest) ([]jobdb.Chapter, error) {
	return append([]jobdb.Chapter(nil), runtime.chapters...), runtime.err
}

type fixtureJobReader struct {
	jobdb.WorkflowRuntime
	key jobdb.JobKey
}

func (reader fixtureJobReader) ListJobs(context.Context, jobdb.ListJobsRequest) (jobdb.ListJobsResponse, error) {
	return jobdb.ListJobsResponse{Jobs: []jobdb.JobSummary{{JobKey: reader.key, JobType: "fixture", RecordKind: jobdb.JobRecordExecution}}}, nil
}

func (reader fixtureJobReader) GetJob(_ context.Context, key jobdb.JobKey) (jobdb.JobInfo, error) {
	if key != reader.key {
		return jobdb.JobInfo{}, jobdb.ErrJobNotFound
	}
	return jobdb.JobInfo{RecordKind: jobdb.JobRecordExecution}, nil
}

func catchFixtureRuntime(t *testing.T, records []jobdb.ExecutionRecord) (jobdb.WorkflowRuntime, jobdb.JobKey) {
	t.Helper()
	key := jobdb.JobKey{TenantId: "tenant", JobId: "fixture"}
	chapters := []jobdb.Chapter{{Ordinal: 0, TaskType: "fixture", Body: jobdb.JobStartChapter{}}}
	for _, record := range records {
		raw, err := json.Marshal(record)
		require.NoError(t, err)
		chapters = append(chapters, jobdb.Chapter{Ordinal: int64(len(chapters)), TaskType: "__execution__", CreatedAt: record.At, Body: jobdb.ExecutionChapter{Record: raw}})
	}
	return catchFrozenRuntime{WorkflowRuntime: fixtureJobReader{key: key}, chapters: chapters}, key
}

func readCatches(t *testing.T, runtime jobdb.WorkflowRuntime, key jobdb.JobKey) wf.CatchHistory {
	t.Helper()
	result, err := wf.ReadCatchHistory(t.Context(), runtime, jobdb.GetJobRunRequest{JobKey: key})
	require.NoError(t, err)
	return result
}
func catchGap(a wf.CatchAttempt, field, reason string) bool {
	for _, g := range a.Gaps {
		if g.Field == field && g.Reason == reason {
			return true
		}
	}
	return false
}
