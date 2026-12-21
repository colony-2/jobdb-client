package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"github.com/colony-2/jobdb-client/pkg/jobdb/runtime/remote"
)

func TestPinnedRemoteConsumer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.Path != "/v1/tenants/t/jobs/missing" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL)
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusNotFound)
		_, _ = writer.Write([]byte(`{"code":"job_not_found"}`))
	}))
	defer server.Close()
	builder, err := builderFor(server.URL)
	if err != nil || builder == nil {
		t.Fatalf("construct SDK with remote runtime: %v", err)
	}
	runtime, err := remote.New(server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.GetJob(t.Context(), jobdb.JobKey{TenantId: "t", JobId: "missing"}); err != jobdb.ErrJobNotFound {
		t.Fatalf("unexpected error: %v", err)
	}
}
