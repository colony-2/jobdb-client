package jobdb

import ()

type SupersedeStatus string

const (
	SupersedeCancelled       SupersedeStatus = "cancelled"
	SupersedeAlreadyFinished SupersedeStatus = "already_finished"
	SupersedeCancelFailed    SupersedeStatus = "cancel_failed"
)

type SupersedeOutcome struct {
	PreviousJobID string          `json:"previousJobId"`
	Status        SupersedeStatus `json:"status"`
}

type JobSupersessionCapability interface{ SupportsJobSupersession() bool }

var ErrJobSupersessionUnsupported = &CellError{"job_supersession_unsupported", 400}
