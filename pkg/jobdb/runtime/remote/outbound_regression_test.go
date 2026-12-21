package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"github.com/stretchr/testify/require"
)

func TestGroupedUnknown404DoesNotImplySchema(t *testing.T) {
	for _, body := range []string{"job schema not found", `{"code":`, `{"code":"other","message":"job schema not found"}`} {
		for _, sentinel := range []error{nil, jobdb.ErrExecutionLeaseLost} {
			err := responseError("append", http.StatusNotFound, []byte(body), sentinel)
			require.Error(t, err)
			require.NotErrorIs(t, err, jobdb.ErrJobSchemaNotFound)
			if sentinel != nil {
				require.ErrorIs(t, err, sentinel)
			}
		}
	}
}

func TestConfigurationRemoteNeverCachesAndSanitizesFailures(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		call := calls.Add(1)
		if call == 2 {
			writer.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(writer, "private database details")
			return
		}
		writer.Header().Set("ETag", fmt.Sprintf(`"cfg-%d"`, call))
		fmt.Fprintf(writer, `{"revision":"cfg-%d","values":{"n":%d}}`, call, call)
	}))
	defer server.Close()
	client, err := New(server.URL, nil)
	require.NoError(t, err)
	first, err := client.GetTenantConfiguration(context.Background(), "a")
	require.NoError(t, err)
	failed, err := client.GetTenantConfiguration(context.Background(), "a")
	require.ErrorIs(t, err, jobdb.ErrConfigurationUnavailable)
	require.Empty(t, failed.Values)
	require.NotContains(t, err.Error(), "private")
	third, err := client.GetTenantConfiguration(context.Background(), "a")
	require.NoError(t, err)
	require.NotEqual(t, first.Revision, third.Revision)
	require.EqualValues(t, 3, calls.Load())
	for _, body := range []string{`{"revision":"cfg-1"}`, `{"revision":"cfg-1","values":null}`, `{"revision":"cfg-1","values":{},"extra":1}`, `{"revision":"cfg-1","values":{"n":1,"n":2}}`} {
		bad := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.Header().Set("ETag", `"cfg-1"`)
			fmt.Fprint(writer, body)
		}))
		t.Cleanup(bad.Close)
		client, err := New(bad.URL, nil)
		require.NoError(t, err)
		_, err = client.GetTenantConfiguration(context.Background(), "a")
		require.ErrorIs(t, err, jobdb.ErrConfigurationFailed)
	}
}

func TestDelegationTransportDoesNotReplayOtherFailuresOrFollowRedirects(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusConflict, http.StatusInternalServerError, http.StatusServiceUnavailable, http.StatusTemporaryRedirect} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			var destinationCalls atomic.Int32
			destination := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				destinationCalls.Add(1)
			}))
			defer destination.Close()
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				calls.Add(1)
				writer.Header().Set("Location", destination.URL)
				writer.WriteHeader(status)
				fmt.Fprint(writer, `{"code":"some_other_failure"}`)
			}))
			defer server.Close()
			client, err := New(server.URL, server.Client())
			require.NoError(t, err)
			request, err := http.NewRequest(http.MethodPost, server.URL+"/v1/tenants/t/jobs/j/leases/l/jobs", strings.NewReader(`{"job":{}}`))
			require.NoError(t, err)
			request.Header.Set("X-JobDB-Lease-Token", delegationTokenPrefix+"opaque.signature")
			response, err := client.raw.Client.Do(request)
			require.NoError(t, err)
			response.Body.Close()
			require.Equal(t, status, response.StatusCode)
			require.EqualValues(t, 1, calls.Load())
			require.Zero(t, destinationCalls.Load())
		})
	}
}

func TestPrimaryGoalLegacyServerNeverReceivesOrdinarySubmit(t *testing.T) {
	var mutations atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodPost || request.Method == http.MethodPut {
			mutations.Add(1)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{}`))
			return
		}
		http.NotFound(writer, request)
	}))
	defer server.Close()
	client, err := New(server.URL, server.Client())
	require.NoError(t, err)
	request := jobdb.SubmitJobRequest{Job: jobdb.SubmitJob{
		TenantId: "tenant", JobID: "dest", GoalID: "goal", Cell: "work", CellRepo: "example.test/work", JobType: "work", Data: jobdb.NewTaskDataOrPanic(nil),
	}}
	_, err = client.SubmitJob(context.Background(), request)
	require.ErrorIs(t, err, jobdb.ErrPrimaryGoalSelectionUnsupported)
	require.Zero(t, mutations.Load())
}

func TestPrimaryGoalOrdinaryLeaseEncodingRejectsSelection(t *testing.T) {
	_, err := submitJobRequestToAPI(context.Background(), jobdb.SubmitJobRequest{Job: jobdb.SubmitJob{TenantId: "tenant", JobID: "dest", GoalID: "goal"}})
	require.ErrorIs(t, err, jobdb.ErrPrimaryGoalSelectionUnsupported)
}

func TestProjectTransportNeverFallsBackAfterUncertainMutation(t *testing.T) {
	var calls atomic.Int32
	lost := errors.New("lost after commit")
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if request.URL.Path != "/v1/projects/c2/jobs" {
			t.Errorf("unexpected mutation path: %s", request.URL.Path)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"jobKey":{"projectId":"c2","jobId":"saved"},"cell":"test","cellId":"id","cellRepo":"example.test/test","goalId":"goal"}`))
	}))
	defer server.Close()
	httpClient := server.Client()
	next := httpClient.Transport
	httpClient.Transport = projectTestTransport(func(request *http.Request) (*http.Response, error) {
		response, err := next.RoundTrip(request)
		if err != nil {
			return response, err
		}
		response.Body.Close()
		return nil, lost
	})
	client, err := NewProjectRuntime(server.URL, httpClient)
	require.NoError(t, err)
	_, err = client.SubmitJob(context.Background(), jobdb.SubmitJobRequest{Job: jobdb.SubmitJob{
		TenantId: "c2", Cell: "test", JobType: "job", Data: jobdb.NewTaskDataOrPanic(nil),
	}})
	require.ErrorIs(t, err, lost)
	require.EqualValues(t, 1, calls.Load())
}

type projectTestTransport func(*http.Request) (*http.Response, error)

func (transport projectTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestGoalFailureJobIDWireDoesNotReplaceSnapshotJobID(t *testing.T) {
	goal := jobdb.GoalInfo{FailureJobID: "marker", Failure: &jobdb.GoalFailure{JobID: "recorded-source", Message: "reason"}}
	raw, err := json.Marshal(goal)
	require.NoError(t, err)
	var decoded jobdb.GoalInfo
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.Equal(t, "marker", decoded.FailureJobID)
	require.NotNil(t, decoded.Failure)
	require.Equal(t, "recorded-source", decoded.Failure.JobID)
}
