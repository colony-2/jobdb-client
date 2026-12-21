package remote

import (
	"context"
	"fmt"
	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"github.com/colony-2/jobdb-client/pkg/jobdb/internal/runtimeapi"
	"net/http"
)

func (r *Runtime) ClearCrashConcern(ctx context.Context, req jobdb.ClearCrashConcernRequest) error {
	if err := req.Validate(); err != nil {
		return err
	}
	resp, err := r.client.ClearCrashConcernWithResponse(ctx, req.JobKey.TenantId, req.JobKey.JobId, runtimeapi.ClearCrashConcernRequest{Reason: stringPtrOrNil(req.Reason), WorkerId: stringPtrOrNil(req.WorkerID)})
	if err != nil {
		return err
	}
	if resp.StatusCode() == http.StatusNoContent {
		return nil
	}
	if resp.StatusCode() == http.StatusBadRequest {
		return fmt.Errorf("%w: %s", jobdb.ErrInvalidCrashConcernRequest, resp.Body)
	}
	return responseErrorWithConflict("clear crash concern", resp.StatusCode(), resp.Body, jobdb.ErrJobNotFound, jobdb.ErrConflict, &req.JobKey, nil)
}
