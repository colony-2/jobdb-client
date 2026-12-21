package remote

import (
	"context"
	"fmt"
	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"github.com/colony-2/jobdb-client/pkg/jobdb/internal/runtimeapi"
	"net/http"
)

var _ jobdb.JobDeletionRuntime = (*Runtime)(nil)

func (r *Runtime) DeleteJobs(ctx context.Context, req jobdb.DeleteJobsRequest) (jobdb.DeleteJobsResponse, error) {
	if err := req.Validate(); err != nil {
		return jobdb.DeleteJobsResponse{}, err
	}
	predicates, err := metadataPredicatesToAPI(req.MetadataFilter)
	if err != nil {
		return jobdb.DeleteJobsResponse{}, fmt.Errorf("%w: %v", jobdb.ErrInvalidJobDeletion, err)
	}
	body := runtimeapi.DeleteJobsRequest{CreatedBefore: req.CreatedBefore, MetadataPredicates: predicates, All: &req.All, DryRun: &req.DryRun}
	if len(req.JobIDs) > 0 {
		body.JobIds = &req.JobIDs
	}
	resp, err := r.client.DeleteJobsWithResponse(ctx, req.TenantID, body)
	if err != nil {
		return jobdb.DeleteJobsResponse{}, err
	}
	if resp.StatusCode() == http.StatusBadRequest {
		return jobdb.DeleteJobsResponse{}, fmt.Errorf("%w: %s", jobdb.ErrInvalidJobDeletion, resp.Body)
	}
	if resp.StatusCode() == http.StatusNotImplemented {
		return jobdb.DeleteJobsResponse{}, jobdb.ErrJobDeletionUnsupported
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		return jobdb.DeleteJobsResponse{}, responseError("delete jobs", resp.StatusCode(), resp.Body, nil)
	}
	return jobdb.DeleteJobsResponse{MatchedCount: resp.JSON200.MatchedCount, DeletedCount: resp.JSON200.DeletedCount}, nil
}
