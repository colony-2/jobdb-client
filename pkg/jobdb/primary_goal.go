package jobdb

import (
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrPrimaryGoalSelectionUnsupported means selection cannot be safely
	// enforced. Callers must not retry through ordinary submission.
	ErrPrimaryGoalSelectionUnsupported = errors.New("primary goal selection is unsupported")
	// ErrPrimaryGoalSelectionForbidden means the caller lacks explicit goal
	// selection authority, even when it can submit jobs to the destination.
	ErrPrimaryGoalSelectionForbidden = errors.New("primary goal selection is forbidden")
	// ErrSubmissionReceiptUnavailable means a committed submission cannot be
	// reconciled. Callers must retain the destination ID rather than republish.
	ErrSubmissionReceiptUnavailable = errors.New("submission receipt is unavailable")
)

// ValidatePrimaryGoalSelection validates request identity without performing
// storage or authority checks. Empty GoalID retains ordinary submission.
func ValidatePrimaryGoalSelection(job SubmitJob) error {
	if job.GoalID == "" {
		return nil
	}
	if err := (GoalKey{TenantId: job.TenantId, GoalID: job.GoalID}).Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(job.JobID) == "" {
		return fmt.Errorf("%w: primary goal selection requires explicit destination job ID", ErrInvalidDependency)
	}
	return (JobKey{TenantId: job.TenantId, JobId: job.JobID}).Validate()
}
