package workflow

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/colony-2/jobdb-client/pkg/internal/commentinvocation"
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
	mu         sync.Mutex
	binding    context.Context
	close      func() error
	closeErr   error
}

func (comments *taskComments) bind(ctx context.Context, access jobdb.InterludeTaskAccess) (context.Context, error) {
	opener, ok := comments.api.(interface {
		OpenInterludeInvocation(context.Context, jobdb.InterludeTaskAccess, func() string) (context.Context, func() error, error)
	})
	if !ok {
		return ctx, nil
	}
	comments.mu.Lock()
	defer comments.mu.Unlock()
	if err := comments.invocation.Err(); err != nil {
		return nil, err
	}
	if comments.binding == nil {
		bound, closeBinding, err := opener.OpenInterludeInvocation(comments.invocation, access, func() string { return executionLeaseToken(comments.lease) })
		if err != nil {
			return nil, err
		}
		comments.binding, comments.close = bound, closeBinding
	}
	return commentinvocation.Copy(ctx, comments.binding), nil
}

func (comments *taskComments) finish() error {
	comments.mu.Lock()
	defer comments.mu.Unlock()
	if comments.close != nil {
		comments.closeErr = comments.close()
		comments.close = nil
	}
	return comments.closeErr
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

// TaskInterludeSubscription belongs to one invocation. Startup is in ascending
// sequence order. Call Listen only after exposing the end of the startup batch.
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
	ctx, err = tc.comments.bind(ctx, access)
	if err != nil {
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
		subscription.Startup = append(subscription.Startup, page.Comments...)
		if page.NextAfter == nil {
			return subscription, nil
		}
		if *page.NextAfter <= after || *page.NextAfter > snapshot.Through {
			return nil, fmt.Errorf("invalid startup comment cursor")
		}
		after = *page.NextAfter
	}
}

// Listen starts best-effort delivery strictly after the startup frontier. The
// callback runs serially, outside the execution engine. A callback error or
// cancellation stops dispatch without failing or writing anything to the job.
// Callback code should respect its context; it must not make replay decisions.
func (subscription *TaskInterludeSubscription) Listen(ctx context.Context, callback func(context.Context, jobdb.Interlude) error) (context.CancelFunc, error) {
	if subscription == nil || callback == nil {
		return nil, jobdb.ErrInvalidInterlude
	}
	access, err := subscription.comments.access()
	if err != nil {
		return nil, err
	}
	if !subscription.comments.listening.CompareAndSwap(false, true) {
		return nil, fmt.Errorf("task comment listener already started")
	}
	ctx, cancel := invocationCallContext(ctx, subscription.comments.invocation)
	ctx, err = subscription.comments.bind(ctx, access)
	if err != nil {
		cancel()
		return nil, err
	}
	go func() {
		defer cancel()
		after := subscription.frontier
		canRecover := commentinvocation.FollowsReplacements(ctx)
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
				for _, item := range page.Comments {
					if ctx.Err() != nil {
						return
					}
					if item.Sequence <= after || item.Sequence > page.Through {
						return
					}
					after = item.Sequence
					if !dispatchComment(ctx, callback, item) {
						return
					}
				}
				if page.NextAfter != nil {
					if len(page.Comments) == 0 || *page.NextAfter != after {
						return
					}
					continue
				}
				after = max(after, page.Through)
			case errors.Is(err, jobdb.ErrExecutionLeaseLost), errors.Is(err, jobdb.ErrJobNotFound), errors.Is(err, jobdb.ErrInterludeReadsUnsupported):
				return
			case errors.Is(err, jobdb.ErrLeasePermissionDenied) && !canRecover:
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
	ctx, err = tc.comments.bind(ctx, access)
	if err != nil {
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
	ctx, err = tc.comments.bind(ctx, access)
	if err != nil {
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
	ctx, err = tc.comments.bind(ctx, access)
	if err != nil {
		return nil, err
	}
	return tc.comments.api.OpenInterludeArtifact(ctx, jobdb.OpenInterludeArtifactRequest{GetInterludeRequest: jobdb.GetInterludeRequest{InterludeRead: jobdb.InterludeRead{JobKey: access.JobKey, Task: &access}, ID: id}, Name: name})
}
