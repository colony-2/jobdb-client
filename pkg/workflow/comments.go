package workflow

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/colony-2/jobdb/pkg/jobdb"
)

type taskComments struct {
	api        jobdb.InterludeReader
	invocation context.Context
	lease      jobdb.ExecutionLease
	job        jobdb.JobKey
	workerID   string
	started    atomic.Bool
	listening  atomic.Bool
}

func (comments *taskComments) access() (jobdb.InterludeTaskAccess, error) {
	if comments == nil {
		return jobdb.InterludeTaskAccess{}, jobdb.ErrInterludeReadsUnsupported
	}
	if err := comments.invocation.Err(); err != nil {
		return jobdb.InterludeTaskAccess{}, err
	}
	workerID := comments.workerID
	if identity, ok := comments.lease.(interface{ LeaseWorkerID() string }); ok && identity.LeaseWorkerID() != "" {
		workerID = identity.LeaseWorkerID()
	}
	return jobdb.InterludeTaskAccess{JobKey: comments.job, LeaseID: comments.lease.LeaseID(), WorkerID: workerID, LeaseToken: executionLeaseToken(comments.lease)}, nil
}

// TaskInterludeSubscription belongs to one invocation. Startup contains only
// inform-task interludes in ascending sequence order. Call Listen only after
// exposing the end of the startup batch.
// Neither opening nor listening changes durable workflow history.
type TaskInterludeSubscription struct {
	Startup  []jobdb.Interlude
	Snapshot jobdb.InterludeStartup
	comments *taskComments
	frontier int64
}

// StartInterludes opts in at task startup. It returns an ordered batch from
// one snapshot and never replays side effects. Call once, at entry to Run.
func (tc TaskContext) StartInterludes(ctx context.Context) (*TaskInterludeSubscription, error) {
	access, err := tc.comments.access()
	if err != nil {
		return nil, err
	}
	if !tc.comments.started.CompareAndSwap(false, true) {
		return nil, fmt.Errorf("task comments already started")
	}
	ctx, cancel := invocationCallContext(ctx, tc.comments.invocation)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	snapshot, err := tc.comments.api.InterludeStartup(ctx, access)
	if err != nil {
		return nil, err
	}
	subscription := &TaskInterludeSubscription{Startup: []jobdb.Interlude{}, Snapshot: snapshot, frontier: snapshot.Through, comments: tc.comments}
	var after int64
	for {
		access, err = tc.comments.access()
		if err != nil {
			return nil, err
		}
		page, err := tc.comments.api.ListStartupInterludes(ctx, access, snapshot, after, 100)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		after, err = interludePageCursor(page, after, snapshot.Through)
		if err != nil {
			return nil, fmt.Errorf("startup: %w", err)
		}
		for _, item := range page.Comments {
			if item.Audience == jobdb.InterludeInformTask {
				subscription.Startup = append(subscription.Startup, item)
			}
		}
		if page.NextAfter == nil {
			return subscription, nil
		}
	}
}

func interludePageCursor(page jobdb.InterludePage, after, through int64) (int64, error) {
	for _, item := range page.Comments {
		if item.Sequence <= after || item.Sequence > through {
			return 0, errors.New("invalid interlude page sequence")
		}
		after = item.Sequence
	}
	if page.NextAfter == nil {
		return max(after, through), nil
	}
	if len(page.Comments) == 0 || *page.NextAfter != after {
		return 0, errors.New("invalid interlude page continuation")
	}
	return after, nil
}

// Listen starts best-effort inform-task delivery after the startup frontier. The
// callback runs serially, outside the execution engine. A callback error or
// cancellation stops dispatch without failing or writing anything to the job.
// Callback code should respect its context; it must not make replay decisions.
func (subscription *TaskInterludeSubscription) Listen(ctx context.Context, callback func(context.Context, jobdb.Interlude) error) (context.CancelFunc, error) {
	if subscription == nil || callback == nil {
		return nil, jobdb.ErrInvalidInterlude
	}
	if _, err := subscription.comments.access(); err != nil {
		return nil, err
	}
	if !subscription.comments.listening.CompareAndSwap(false, true) {
		return nil, fmt.Errorf("task comment listener already started")
	}
	ctx, cancel := invocationCallContext(ctx, subscription.comments.invocation)
	if err := ctx.Err(); err != nil {
		cancel()
		return nil, err
	}
	go func() {
		defer cancel()
		after := subscription.frontier
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for ctx.Err() == nil {
			access, err := subscription.comments.access()
			if err != nil {
				return
			}
			page, err := subscription.comments.api.ListInterludes(ctx, jobdb.ListInterludesRequest{InterludeRead: jobdb.InterludeRead{JobKey: access.JobKey, Task: &access}, After: after, Limit: 100})
			switch {
			case err == nil:
				after, err = interludePageCursor(page, after, page.Through)
				if err != nil {
					return
				}
				for _, item := range page.Comments {
					if ctx.Err() != nil {
						return
					}
					if item.Audience == jobdb.InterludeInformTask && !dispatchComment(ctx, callback, item) {
						return
					}
				}
				if page.NextAfter != nil {
					continue
				}
			case errors.Is(err, jobdb.ErrExecutionLeaseLost), errors.Is(err, jobdb.ErrJobNotFound), errors.Is(err, jobdb.ErrInterludeReadsUnsupported):
				return
			case errors.Is(err, jobdb.ErrLeasePermissionDenied), errors.Is(err, jobdb.ErrCellForbidden), errors.Is(err, jobdb.ErrProjectUnavailable), errors.Is(err, jobdb.ErrProjectAccessDenied):
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return cancel, nil
}

func dispatchComment(ctx context.Context, callback func(context.Context, jobdb.Interlude) error, item jobdb.Interlude) (proceed bool) {
	defer func() {
		if recover() != nil {
			proceed = false
		}
	}()
	return callback(ctx, item) == nil
}

// ListInterludes manually reads eligible comments, including older comments
// excluded from startup. The scope is always this live invocation's job.
func (tc TaskContext) ListInterludes(ctx context.Context, after int64, through *int64, limit int) (jobdb.InterludePage, error) {
	access, err := tc.comments.access()
	if err != nil {
		return jobdb.InterludePage{}, err
	}
	ctx, cancel := invocationCallContext(ctx, tc.comments.invocation)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return jobdb.InterludePage{}, err
	}
	return tc.comments.api.ListInterludes(ctx, jobdb.ListInterludesRequest{InterludeRead: jobdb.InterludeRead{JobKey: access.JobKey, Task: &access}, After: after, Through: through, Limit: limit})
}

func (tc TaskContext) GetInterlude(ctx context.Context, id string) (jobdb.Interlude, error) {
	access, err := tc.comments.access()
	if err != nil {
		return jobdb.Interlude{}, err
	}
	ctx, cancel := invocationCallContext(ctx, tc.comments.invocation)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return jobdb.Interlude{}, err
	}
	return tc.comments.api.GetInterlude(ctx, jobdb.GetInterludeRequest{InterludeRead: jobdb.InterludeRead{JobKey: access.JobKey, Task: &access}, ID: id})
}

func (tc TaskContext) OpenInterludeArtifact(ctx context.Context, id, name string) (jobdb.ArtifactReader, error) {
	access, err := tc.comments.access()
	if err != nil {
		return nil, err
	}
	ctx, cancel := invocationCallContext(ctx, tc.comments.invocation)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return tc.comments.api.OpenInterludeArtifact(ctx, jobdb.OpenInterludeArtifactRequest{GetInterludeRequest: jobdb.GetInterludeRequest{InterludeRead: jobdb.InterludeRead{JobKey: access.JobKey, Task: &access}, ID: id}, Name: name})
}
