package remote

import (
	"context"
	"errors"
	"github.com/colony-2/jobdb-client/pkg/internal/commentinvocation"
	"github.com/colony-2/jobdb/pkg/jobdb"
	"github.com/google/uuid"
	"net/http"
	"sync/atomic"
	"time"
)

const commentInvocationHeader = "X-JobDB-Comment-Invocation"

const commentInvocationSentAtHeader = "X-JobDB-Comment-Invocation-Sent-At-Ns"

const (
	commentInvocationTTL     = 5 * time.Second
	commentInvocationRefresh = time.Second
	commentInvocationSkew    = time.Second
)

func validCommentInvocationID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.Version() == 4 && parsed.String() == id
}

// OpenInterludeInvocation binds owner comment calls and new comment delegations
// to this invocation. The returned context follows replacement bindings; grants
// already issued remain tied to their issuing ID. Close waits for acknowledged
// revocation or expiry and reports a failure to revoke any known binding.
// If the initial registration might have committed without a receipt, Open
// waits for its possible authority to expire before returning the error, even
// if ctx has been canceled.
// currentToken, if non-nil, supplies the latest owner token for the same lease
// on renew, recovery, and close. It must be safe to call from the renewal goroutine.
func (r *Runtime) OpenInterludeInvocation(ctx context.Context, task jobdb.InterludeTaskAccess, currentToken func() string) (context.Context, func() error, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	sentAt := time.Now()
	possibleUntil := sentAt.Add(commentInvocationTTL)
	id, err := r.registerCommentInvocation(ctx, jobdb.InterludeRead{JobKey: task.JobKey, Task: &task}, sentAt)
	if err != nil {
		waitForCommentInvocationExpiry(possibleUntil)
		return nil, nil, err
	}
	read := func() jobdb.InterludeRead {
		access := task
		if currentToken != nil {
			access.LeaseToken = currentToken()
		}
		return jobdb.InterludeRead{JobKey: task.JobKey, Task: &access}
	}
	var current atomic.Value
	current.Store(id)
	bound := commentinvocation.BindSource(ctx, func() string { return current.Load().(string) })
	worker, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	var closeErr error
	go func() {
		defer close(done)
		closeErr = r.runCommentInvocation(worker, read, id, possibleUntil, func(replacement string) { current.Store(replacement) })
	}()
	closeInvocation := func() error {
		cancel()
		<-done
		return closeErr
	}
	return bound, closeInvocation, nil
}

func (runtime *Runtime) registerCommentInvocation(ctx context.Context, read jobdb.InterludeRead, sentAt time.Time) (string, error) {
	path := runtime.commentPath(read) + "/invocation"
	response, err := runtime.commentRequestAt(ctx, http.MethodPost, read, path, nil, nil, sentAt)
	if err != nil {
		return "", err
	}
	response.Body.Close()
	id := response.Header.Get(commentInvocationHeader)
	if !validCommentInvocationID(id) {
		return "", jobdb.ErrLeasePermissionDenied
	}
	return id, nil
}

func (runtime *Runtime) runCommentInvocation(ctx context.Context, read func() jobdb.InterludeRead, id string, possibleUntil time.Time, publish func(string)) error {
	call := func(ctx context.Context, method string, sentAt time.Time) error {
		requestCtx, cancel := context.WithTimeout(commentinvocation.Bind(ctx, id), commentInvocationRefresh)
		defer cancel()
		access := read()
		reply, err := runtime.commentRequestAt(requestCtx, method, access, runtime.commentPath(access)+"/invocation", nil, nil, sentAt)
		if err == nil {
			reply.Body.Close()
		}
		return err
	}
	ticker := time.NewTicker(commentInvocationRefresh)
	defer ticker.Stop()
	retiring := false
renew:
	for {
		select {
		case <-ctx.Done():
			break renew
		case <-ticker.C:
		}
		if ctx.Err() != nil {
			break
		}
		if id != "" {
			if !retiring {
				sentAt := time.Now()
				if err := call(ctx, http.MethodPatch, sentAt); errors.Is(err, jobdb.ErrLeasePermissionDenied) {
					retiring = true
				} else {
					possibleUntil = sentAt.Add(commentInvocationTTL)
				}
			}
			if !retiring || call(ctx, http.MethodDelete, time.Time{}) != nil {
				continue
			}
			id = ""
			publish("")
			possibleUntil = time.Time{}
		}
		if ctx.Err() != nil || time.Now().Before(commentInvocationDrainDeadline(possibleUntil)) {
			continue
		}
		attempt, cancel := context.WithTimeout(ctx, commentInvocationRefresh)
		sentAt := time.Now()
		possibleUntil = sentAt.Add(commentInvocationTTL)
		replacement, err := runtime.registerCommentInvocation(attempt, read(), sentAt)
		cancel()
		if err != nil {
			continue
		}
		id, retiring = replacement, false
		publish(id)
	}
	var err error
	if id != "" {
		err = call(context.WithoutCancel(ctx), http.MethodDelete, time.Time{})
		if err == nil {
			return nil
		}
	}
	waitForCommentInvocationExpiry(possibleUntil)
	return err
}

func waitForCommentInvocationExpiry(possibleUntil time.Time) {
	if remaining := time.Until(commentInvocationDrainDeadline(possibleUntil)); remaining > 0 {
		time.Sleep(remaining)
	}
}

func commentInvocationDrainDeadline(possibleUntil time.Time) time.Time {
	if possibleUntil.IsZero() {
		return possibleUntil
	}
	return possibleUntil.Add(commentInvocationSkew)
}
