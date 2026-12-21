package remote

import (
	"context"
	"github.com/colony-2/jobdb-client/pkg/jobdb"
)

const jobSupersessionCapabilityPath = "/v1/capabilities/job-supersession"

func supportsSupersession(runtime jobdb.WorkflowRuntime) bool {
	capability, ok := runtime.(jobdb.JobSupersessionCapability)
	return ok && capability.SupportsJobSupersession()
}

func requireSupersession(runtime jobdb.WorkflowRuntime, target string) error {
	if target == "" {
		return nil
	}
	if !supportsSupersession(runtime) {
		return jobdb.ErrJobSupersessionUnsupported
	}
	return nil
}

func (r *Runtime) requireSupersession(ctx context.Context, target string) error {
	if target == "" {
		return nil
	}
	response, err := r.client.GetJobSupersessionCapabilityWithResponse(ctx)
	if err != nil {
		return err
	}
	if response.JSON200 == nil || !response.JSON200.Supported {
		return jobdb.ErrJobSupersessionUnsupported
	}
	return nil
}
