package cli

import (
	"bytes"
	"context"
	"fmt"
	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func runListCLI(url string, args ...string) (string, string, error) {
	cmd := testRoot()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs(append(args, "-u", url))
	err := cmd.Execute()
	return stdout.String(), stderr.String(), err
}

func TestListCLIInvalidSelectors(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(500)
	}))
	defer server.Close()
	for _, cmd := range []string{"config", "secrets"} {
		cases := [][]string{
			nil, {"--project", "one", "--tenant", "two"}, {"--tenant", "two", "--project", "one"},
			{"--project", "\xff"}, {"--project", ""}, {"--project", "one", "extra"},
		}
		if cmd == "config" {
			cases = append(cases, []string{"-t", "one", "--cell-only"}, []string{"-t", "one", "--cell="},
				[]string{"-t", "one", "--cell", "../build"}, []string{"-t", "one", "--cell", "\xff"},
				[]string{"-t", "one", "--scope", "cell"}, []string{"-t", "one", "--cell-id", "opaque"})
		}
		for _, args := range cases {
			stdout, _, err := runListCLI(server.URL, append([]string{cmd, "list"}, args...)...)
			require.Error(t, err, args)
			require.Empty(t, stdout)
		}
	}
	require.Zero(t, requests.Load())
}

func TestConfigurationListFailedResponses(t *testing.T) {
	const sentinel = "never-print-config-sentinel"
	var requests atomic.Int32
	for _, test := range []struct {
		name, body string
		status     int
		err        error
	}{
		{"old server", sentinel, 404, jobdb.ErrScopedConfigurationUnsupported},
		{"missing cell", `{"code":"configuration_target_not_found","message":"` + sentinel + `"}`, 404, jobdb.ErrCellNotFound},
		{"unsupported backend", sentinel, 501, jobdb.ErrScopedConfigurationUnsupported},
		{"denied", sentinel, 403, jobdb.ErrConfigurationForbidden},
		{"redirect", sentinel, 302, jobdb.ErrConfigurationFailed},
		{"malformed", `{"revision":"cfg-test","values":{"key":"` + sentinel + `","key":true}}`, 200, jobdb.ErrConfigurationFailed},
		{"oversized", `{"revision":"cfg-test","values":{"key":"` + sentinel + strings.Repeat("x", 1<<20) + `"}}`, 200, jobdb.ErrConfigurationFailed},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.Header().Set("ETag", `"cfg-test"`)
				w.Header().Set("Location", "/must-not-follow")
				w.WriteHeader(test.status)
				_, _ = fmt.Fprint(w, test.body)
			}))
			defer server.Close()
			before := requests.Load()
			stdout, stderr, err := runListCLI(server.URL, "config", "list", "--project", "demo", "--cell", "build")
			require.ErrorIs(t, err, test.err)
			require.Empty(t, stdout)
			require.NotContains(t, stderr+err.Error(), sentinel)
			require.Equal(t, before+1, requests.Load())
		})
	}
}

func TestConfigurationListTimedOutResponse(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		writer.Header().Set("ETag", `"cfg-demo"`)
		_, _ = io.WriteString(writer, `{"revision":"cfg-demo","values":{"incomplete":"private-config`)
		writer.(http.Flusher).Flush()
		<-request.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	cmd := testRoot()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"config", "list", "--project", "demo", "--cell", "build", "-u", server.URL})
	err := cmd.ExecuteContext(ctx)
	require.Error(t, err)
	require.Empty(t, stdout.String())
	require.NotContains(t, stderr.String()+err.Error(), "private-config")
	require.EqualValues(t, 1, requests.Load())
}

func TestConfigurationCLISanitizesFailures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		_, _ = io.WriteString(w, "private-value-and-token")
	}))
	defer server.Close()
	cmd := testRoot()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"config", "remove", "x", "-t", "a", "-u", server.URL})
	err := cmd.ExecuteContext(context.Background())
	require.ErrorIs(t, err, jobdb.ErrConfigurationFailed)
	require.NotContains(t, out.String(), "private-value-and-token")
}

func TestConfigurationCLILocalValidationDiagnostics(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	limits := (jobdb.ConfigurationLimits{}).WithDefaults()
	private := "private-value-and-token"
	invalidUTF8 := private + string([]byte{255})
	for _, tc := range []struct {
		name     string
		args     []string
		input    string
		message  string
		sentinel error
	}{
		{"missing tenant", []string{"set", "region", "-f", "config.json"}, "", "--project is required", jobdb.ErrInvalidConfigurationRequest},
		{"add missing tenant", []string{"add", "region", "-f", "-"}, "", "--project is required", jobdb.ErrInvalidConfigurationRequest},
		{"remove missing tenant", []string{"remove", "region"}, "", "--project is required", jobdb.ErrInvalidConfigurationRequest},
		{"empty tenant", []string{"remove", "region", "-t", ""}, "", "--project is required", jobdb.ErrInvalidConfigurationRequest},
		{"invalid tenant", []string{"remove", "region", "-t", invalidUTF8}, "", "--project must be valid UTF-8", jobdb.ErrInvalidConfigurationRequest},
		{"empty name", []string{"remove", "", "-t", "a"}, "", "configuration name must be nonempty UTF-8", jobdb.ErrInvalidConfigurationRequest},
		{"invalid name", []string{"remove", invalidUTF8, "-t", "a"}, "", "configuration name must be nonempty UTF-8", jobdb.ErrInvalidConfigurationRequest},
		{"oversized name", []string{"set", strings.Repeat("x", limits.MaxNameBytes+1), "-t", "a", "-f", "-"}, "null", "configuration name exceeds", jobdb.ErrConfigurationTooLarge},
		{"missing file option", []string{"set", "region", "-t", "a"}, "", "--value-file (-f) is required", jobdb.ErrInvalidConfigurationRequest},
		{"missing file", []string{"set", "region", "-t", "a", "-f", filepath.Join(t.TempDir(), "missing")}, "", "configuration value file could not be opened", nil},
		{"unquoted string", []string{"set", "region", "--json", "-t", "a", "-f", "-"}, private, "strings need double quotes", jobdb.ErrInvalidConfigurationRequest},
		{"empty value", []string{"set", "region", "--json", "-t", "a", "-f", "-"}, "", "single valid UTF-8 JSON value", jobdb.ErrInvalidConfigurationRequest},
		{"invalid UTF8", []string{"set", "region", "-t", "a", "-f", "-"}, `"` + invalidUTF8 + `"`, "configuration string must be valid UTF-8", jobdb.ErrInvalidConfigurationRequest},
		{"duplicate keys", []string{"set", "region", "--json", "-t", "a", "-f", "-"}, `{"x":1,"x":2}`, "unique object keys", jobdb.ErrInvalidConfigurationRequest},
		{"multiple values", []string{"set", "region", "--json", "-t", "a", "-f", "-"}, `1 2`, "single valid UTF-8 JSON value", jobdb.ErrInvalidConfigurationRequest},
		{"oversized value", []string{"set", "region", "-t", "a", "-f", "-"}, `"` + strings.Repeat("x", limits.MaxValueBytes) + `"`, "configuration value exceeds", jobdb.ErrConfigurationTooLarge},
		{"escaped string too large", []string{"set", "region", "-t", "a", "-f", "-"}, strings.Repeat("\n", limits.MaxValueBytes/2), "configuration value exceeds", jobdb.ErrConfigurationTooLarge},
		{"JSON invalid UTF8", []string{"set", "region", "-t", "a", "-f", "-", "-j"}, `"` + invalidUTF8 + `"`, "single valid UTF-8 JSON value", jobdb.ErrInvalidConfigurationRequest},
		{"invalid revision", []string{"remove", "region", "-t", "a", "--if-match", private}, "", "--if-match must be one quoted revision ETag", jobdb.ErrInvalidConfigurationRequest},
		{"invalid URL", []string{"remove", "region", "-t", "a", "-u", "not-a-url"}, "", "--url (-u) must be an HTTP(S) server URL", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := testRoot()
			cmd.SetArgs(append([]string{"config", "-u", server.URL}, tc.args...))
			cmd.SetIn(strings.NewReader(tc.input))
			var output bytes.Buffer
			cmd.SetOut(&output)
			cmd.SetErr(&output)
			err := cmd.Execute()
			require.ErrorContains(t, err, tc.message)
			if tc.sentinel != nil {
				require.ErrorIs(t, err, tc.sentinel)
			}
			require.Contains(t, output.String(), tc.message)
			require.NotContains(t, err.Error(), private)
			require.NotContains(t, output.String(), private)
		})
	}
	require.Zero(t, requests.Load(), "invalid local input reached the server")
}
