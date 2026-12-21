package remote

import (
	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"github.com/colony-2/jobdb-client/pkg/jobdb/internal/runtimeapi"
	"strconv"
)

func delegationSnapshot(c delegationClaims, token string) runtimeapi.ExecutionLease {
	state := jobdb.ExecutionState{}
	revision := "0"
	if c.Grant.Permissions.ResourceBackoff {
		state.CrashBudgetRemaining = c.ExecutionState.CrashBudgetRemaining
		state.ResourceBackoff = c.ExecutionState.ResourceBackoff
		revision = strconv.FormatInt(c.ClientPayloadRevision, 10)
		// Resume carries history coordinates. Only an unrestricted chapter reader
		// may receive that selection; resource permission alone grants no reads.
		if c.Grant.Permissions.Read != nil && c.Grant.Permissions.Read.Any {
			state.ResourceResume = c.ExecutionState.ResourceResume
			state.TaskWait = c.ExecutionState.TaskWait
		}
	}
	wire, _ := executionStateToAPI(state)
	return runtimeapi.ExecutionLease{LeaseId: c.Parent.LeaseID, LeaseToken: token, Job: toAPIJobHandle(jobdb.JobHandle{JobKey: c.key(), Cell: c.Parent.Cell.Cell, CellID: c.Parent.Cell.CellID, CellRepo: c.Parent.Cell.CellRepo}),
		WorkerId: &c.Parent.WorkerID, ExpiresAt: &c.ExpiresAt, Route: runtimeapi.Route(c.Route),
		ClientPayloadRevision: revision, ExecutionState: wire, Delegation: &c.Grant}
}
