package remote

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"github.com/colony-2/jobdb-client/pkg/jobdb/internal/runtimeapi"
	"github.com/colony-2/jobdb-client/pkg/jobdb/internal/secretsutil"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
)

func isSecretResolutionPath(path string) bool {
	p := strings.Split(path, "/")
	return len(p) == 10 && p[1] == "v1" && p[2] == "tenants" && p[4] == "jobs" && p[6] == "leases" && p[8] == "secrets" && p[9] == "resolve"
}

// ResolveSecrets calls the lease-scoped API without exposing raw transport errors
// or response bodies to workflow failure reporting.
func (r *Runtime) ResolveSecrets(ctx context.Context, req jobdb.ResolveSecretsRequest) (jobdb.SecretResolveResult, error) {
	limits := (jobdb.SecretLimits{}).WithDefaults()
	if err := secretsutil.Names(req.Names, limits.MaxRequestBytes); err != nil {
		return jobdb.SecretResolveResult{}, err
	}
	httpReq, err := runtimeapi.NewResolveSecretsWithLeaseRequest(r.raw.Server, req.JobKey.TenantId, req.JobKey.JobId, req.LeaseID, &runtimeapi.ResolveSecretsWithLeaseParams{XJobDBLeaseToken: req.LeaseToken}, runtimeapi.ResolveSecretsBody{Names: req.Names})
	if err != nil {
		return jobdb.SecretResolveResult{}, secretsutil.SafeError(err)
	}
	ctx, cancel := context.WithTimeout(ctx, limits.LookupTimeout)
	defer cancel()
	httpReq = httpReq.WithContext(ctx)
	for _, edit := range r.raw.RequestEditors {
		if err := edit(ctx, httpReq); err != nil {
			return jobdb.SecretResolveResult{}, secretsutil.SafeError(err)
		}
	}
	client := r.raw.Client
	if original, ok := client.(*http.Client); ok {
		clone := *original
		clone.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &clone
	}
	resp, err := client.Do(httpReq)
	if errors.Is(err, jobdb.ErrLeasePermissionDenied) {
		return jobdb.SecretResolveResult{}, jobdb.ErrLeasePermissionDenied
	}
	if err != nil {
		return jobdb.SecretResolveResult{}, secretsutil.SafeError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 && isDelegationToken(req.LeaseToken) {
		return jobdb.SecretResolveResult{}, jobdb.ErrExecutionLeaseLost
	}
	if resp.StatusCode == 403 && isDelegationToken(req.LeaseToken) {
		return jobdb.SecretResolveResult{}, jobdb.ErrLeasePermissionDenied
	}
	if resp.StatusCode != 200 {
		return jobdb.SecretResolveResult{}, secretsutil.StatusError(resp.StatusCode)
	}
	// Decode required value fields explicitly: a malformed response must not turn
	// an omitted value into an apparently valid empty credential.
	var body struct {
		Secrets map[string]struct {
			Value     *string          `json:"value"`
			Version   string           `json:"version,omitempty"`
			ExpiresAt *json.RawMessage `json:"expiresAt,omitempty"`
		} `json:"secrets"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limits.MaxResponseBytes+1))
	if err != nil || int64(len(raw)) > limits.MaxResponseBytes || !utf8.Valid(raw) || json.Unmarshal(raw, &body) != nil || body.Secrets == nil {
		return jobdb.SecretResolveResult{}, jobdb.ErrSecretResolutionFailed
	}
	var result jobdb.SecretResolveResult
	if json.Unmarshal(raw, &result) != nil {
		return jobdb.SecretResolveResult{}, jobdb.ErrSecretResolutionFailed
	}
	for _, v := range body.Secrets {
		if v.Value == nil {
			return jobdb.SecretResolveResult{}, jobdb.ErrSecretResolutionFailed
		}
	}
	return secretsutil.Result(result, req.Names, limits.MaxResponseBytes)
}

func (l *remoteExecutionLease) ResolveSecrets(ctx context.Context, names []string) (jobdb.SecretResolveResult, error) {
	return l.runtime.ResolveSecrets(ctx, jobdb.ResolveSecretsRequest{JobKey: l.jobKey, LeaseID: l.leaseID, LeaseToken: l.LeaseToken(), Names: names})
}
