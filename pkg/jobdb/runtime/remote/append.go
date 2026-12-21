package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"github.com/colony-2/jobdb-client/pkg/jobdb/internal/runtimeapi"
)

func appendToAPI(ctx context.Context, q jobdb.StartOrAppendJobRequest) (runtimeapi.StartOrAppendJobRequest, error) {
	if !json.Valid(q.Job.Append) || q.Job.Job.JobID != "" || q.Job.Job.GoalID != "" || q.Job.Job.Supersede != "" || len(q.Job.Job.Dependencies) > 0 || len(q.Job.Job.Prerequisites) > 0 {
		return runtimeapi.StartOrAppendJobRequest{}, jobdb.ErrInvalidAppendRequest
	}
	base, err := submitJobRequestToAPI(ctx, jobdb.SubmitJobRequest{Job: q.Job.Job, WorkerID: q.WorkerID, RequestTime: q.RequestTime})
	if err != nil {
		return runtimeapi.StartOrAppendJobRequest{}, err
	}
	b := base.Job
	template := runtimeapi.AppendJobTemplate{JobType: b.JobType, Cell: b.Cell, CellRepo: b.CellRepo, Data: b.Data, RunPolicy: b.RunPolicy, Metadata: b.Metadata, Schema: b.Schema, AvailableAt: b.AvailableAt, ClientPayloadUpdate: b.ClientPayloadUpdate}
	return runtimeapi.StartOrAppendJobRequest{AppendKey: q.Job.AppendKey, MaxInputs: &q.Job.MaxInputs, Job: template, Append: q.Job.Append, AppendArtifacts: &q.Job.AppendArtifacts, WorkerId: base.WorkerId, RequestTime: base.RequestTime}, nil
}

func (r *Runtime) StartOrAppendJob(ctx context.Context, q jobdb.StartOrAppendJobRequest) (jobdb.JobHandle, error) {
	body, err := appendToAPI(ctx, q)
	if err != nil {
		return jobdb.JobHandle{}, err
	}
	resp, err := r.client.StartOrAppendJobWithResponse(ctx, q.Job.Job.TenantId, body)
	if err != nil {
		return jobdb.JobHandle{}, jobdb.ClassifyRuntimeIO(err, "http_response", nil, nil)
	}
	if resp.JSON200 == nil {
		return jobdb.JobHandle{}, responseError("start or append job", resp.StatusCode(), resp.Body, nil)
	}
	return fromAPIJobHandle(*resp.JSON200)
}

func (l *remoteExecutionLease) StartOrAppendJob(ctx context.Context, q jobdb.StartOrAppendJobRequest) (jobdb.JobHandle, error) {
	body, err := appendToAPI(ctx, q)
	if err != nil {
		return jobdb.JobHandle{}, err
	}
	resp, err := l.runtime.client.StartOrAppendJobWithLeaseWithResponse(ctx, l.jobKey.TenantId, l.jobKey.JobId, l.leaseID, &runtimeapi.StartOrAppendJobWithLeaseParams{XJobDBLeaseToken: l.LeaseToken()}, body)
	if err != nil {
		return jobdb.JobHandle{}, jobdb.ClassifyRuntimeIO(err, "http_response", nil, nil)
	}
	if resp.JSON200 == nil {
		return jobdb.JobHandle{}, responseError("start or append job with lease", resp.StatusCode(), resp.Body, jobdb.ErrExecutionLeaseLost)
	}
	return fromAPIJobHandle(*resp.JSON200)
}

func appendResponseError(body []byte) error {
	var e struct{ Code, Message string }
	if json.Unmarshal(body, &e) != nil {
		return nil
	}
	switch e.Code {
	case "invalid_append_request":
		return fmt.Errorf("%w: %s", jobdb.ErrInvalidAppendRequest, e.Message)
	case "append_busy":
		return fmt.Errorf("%w: %s", jobdb.ErrAppendBusy, e.Message)
	}
	return nil
}
