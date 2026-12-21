package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"github.com/stretchr/testify/require"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type configurationSessionLease struct {
	*sessionTestLease
	read func(context.Context) (jobdb.ConfigurationSnapshot, error)
}

func (l *configurationSessionLease) GetConfiguration(ctx context.Context) (jobdb.ConfigurationSnapshot, error) {
	return l.read(ctx)
}

func TestConfigurationContextErrorsAndLateResults(t *testing.T) {
	_, err := (TaskContext{}).GetConfiguration(context.Background())
	require.ErrorIs(t, err, jobdb.ErrExecutionLeaseLost)
	runner := &workerRunner{replay: true}
	_, err = runner.GetConfiguration(context.Background())
	require.ErrorIs(t, err, ErrReplayShouldNeverMutate)
	runner.replay = false
	_, err = runner.GetConfiguration(context.Background())
	require.ErrorIs(t, err, jobdb.ErrExecutionLeaseLost)
	ctx, cancel := context.WithCancel(context.Background())
	lease := &configurationSessionLease{sessionTestLease: newSessionTestLease()}
	lease.read = func(callCtx context.Context) (jobdb.ConfigurationSnapshot, error) {
		cancel()
		<-callCtx.Done()
		return jobdb.ConfigurationSnapshot{Values: map[string]json.RawMessage{}}, nil
	}
	runner = &workerRunner{ctx: ctx, lease: lease}
	result, err := runner.GetConfiguration(context.Background())
	require.ErrorIs(t, err, jobdb.ErrConfigurationUnavailable)
	require.Empty(t, result.Revision)
}

func TestConfigurationLookupAllowsRenewalAndDoesNotCoalesce(t *testing.T) {
	base := newSessionTestLease()
	started := make(chan struct{}, 2)
	renewed := make(chan struct{})
	release := make(chan struct{})
	lease := &configurationSessionLease{sessionTestLease: base}
	var renewals atomic.Int32
	lease.read = func(ctx context.Context) (jobdb.ConfigurationSnapshot, error) {
		started <- struct{}{}
		select {
		case <-release:
			return jobdb.ConfigurationSnapshot{Values: map[string]json.RawMessage{}}, nil
		case <-ctx.Done():
			return jobdb.ConfigurationSnapshot{}, ctx.Err()
		}
	}
	base.renew = func(context.Context) (jobdb.RenewableExecutionLease, error) {
		n := renewals.Add(1)
		next := *base
		next.expiry = time.Now().Add(600 * time.Millisecond)
		if n == 2 {
			close(renewed)
		}
		return &configurationSessionLease{sessionTestLease: &next, read: lease.read}, nil
	}
	session, err := startLeaseSession(context.Background(), lease)
	require.NoError(t, err)
	defer session.close()
	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { _, e := session.GetConfiguration(context.Background()); done <- e }()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent read was coalesced")
		}
	}
	select {
	case <-renewed:
	case <-time.After(2 * time.Second):
		t.Fatal("configuration read blocked renewal")
	}
	close(release)
	require.NoError(t, <-done)
	require.NoError(t, <-done)
}

type expiredConfigurationTask struct {
	captured chan TaskContext
	release  chan struct{}
}

func (*expiredConfigurationTask) Name() string { return "expired-task" }
func (w *expiredConfigurationTask) Run(ctx TaskContext, input TaskData) (TaskData, error) {
	if _, err := ctx.GetConfiguration(context.Background()); err != nil {
		return nil, err
	}
	w.captured <- ctx
	<-w.release
	return input, nil
}

type catchesConfigurationTaskTimeout struct{ task *expiredConfigurationTask }

func (*catchesConfigurationTaskTimeout) Name() string { return "catches-timeout" }
func (w *catchesConfigurationTaskTimeout) Run(ctx ExecutionContext, input JobData) (JobData, error) {
	_, err := ctx.DoTask(TaskCall{Site: "task", Command: []byte("{}"), TaskType: w.task.Name(), ContractVersion: 1, Policy: RunPolicy{InvocationTimeout: AsDuration(20 * time.Millisecond)}}, func(context.Context) (TaskData, error) { return input, nil })
	if err == nil {
		return nil, fmt.Errorf("task did not time out")
	}
	taskCtx := <-w.task.captured
	_, secretErr := taskCtx.GetConfiguration(context.Background())
	close(w.task.release)
	if secretErr == nil {
		return nil, fmt.Errorf("expired task context still resolved secrets")
	}
	// The job still has a live lease; its own context remains usable.
	_, err = ctx.GetConfiguration(context.Background())
	return input, err
}

func TestTaskConfigurationContextExpiresWhileJobLeaseRemainsLive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		key := JobKey{TenantId: "tenant", JobId: "configuration-timeout"}
		runtime := newRunnerTestRuntime()
		task := &expiredConfigurationTask{captured: make(chan TaskContext, 1), release: make(chan struct{})}
		worker := &catchesConfigurationTaskTimeout{task: task}
		seedJobStartForTest(t, runtime, key, worker.Name(), NewTaskDataOrPanic("input"), RunPolicy{})
		base := &fakeExecutionLease{leaseID: "lease", job: JobHandle{JobKey: key}, route: Route{JobType: worker.Name()}}
		var reads atomic.Int32
		lease := &cacheTestLease{fakeExecutionLease: base, configuration: func(context.Context) (ConfigurationSnapshot, error) {
			reads.Add(1)
			return ConfigurationSnapshot{Revision: "cfg-0", Values: map[string]json.RawMessage{}}, nil
		}}
		runner := newWorkerRunner(runtime, mustWorkSetForRunnerTest(t, worker, task), lease, workerRunnerOptions{})
		_, err := runner.DoJob(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, reads.Load())
	})
}
