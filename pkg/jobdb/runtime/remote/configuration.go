package remote

import (
	"context"
	"encoding/json"
	"github.com/colony-2/jobdb-client/pkg/jobdb/internal/configuration"
	"github.com/colony-2/jobdb-client/pkg/jobdb/internal/runtimeapi"
	"github.com/colony-2/jobdb/pkg/jobdb"
	"io"
	"net/http"
	"strings"
)

func isConfigurationPath(path string) bool {
	p := strings.Split(path, "/")
	if len(p) < 5 || p[1] != "v1" || p[2] != "tenants" && p[2] != "projects" {
		return false
	}
	return (len(p) == 5 || len(p) == 6) && p[4] == "configuration" ||
		(len(p) == 7 || len(p) == 8) && p[4] == "cells" && p[6] == "configuration" ||
		isNamedCellConfigurationPath(p) ||
		len(p) == 9 && p[4] == "jobs" && p[6] == "leases" && p[8] == "configuration"
}

func isNamedCellConfigurationPath(parts []string) bool {
	return len(parts) == 8 && parts[4] == "cells" && parts[5] == "by-name" && parts[7] == "configuration"
}

var _ jobdb.ConfigurationAdmin = (*Runtime)(nil)

func (r *Runtime) GetConfiguration(ctx context.Context, req jobdb.GetConfigurationRequest) (jobdb.ConfigurationSnapshot, error) {
	if req.JobKey.Validate() != nil || req.LeaseID == "" || req.LeaseToken == "" {
		return jobdb.ConfigurationSnapshot{}, jobdb.ErrExecutionLeaseLost
	}
	httpReq, err := runtimeapi.NewGetConfigurationWithLeaseRequest(r.raw.Server, req.JobKey.TenantId, req.JobKey.JobId, req.LeaseID, &runtimeapi.GetConfigurationWithLeaseParams{XJobDBLeaseToken: req.LeaseToken})
	if err != nil {
		return jobdb.ConfigurationSnapshot{}, configuration.SafeError(err)
	}
	result, _, err := r.configurationRequest(ctx, httpReq, true)
	return result, err
}

func (l *remoteExecutionLease) GetConfiguration(ctx context.Context) (jobdb.ConfigurationSnapshot, error) {
	if l.delegation != nil {
		return jobdb.ConfigurationSnapshot{}, jobdb.ErrLeasePermissionDenied
	}
	return l.runtime.GetConfiguration(ctx, jobdb.GetConfigurationRequest{JobKey: l.jobKey, LeaseID: l.leaseID, LeaseToken: l.LeaseToken()})
}

func (r *Runtime) GetTenantConfiguration(ctx context.Context, tenant string) (jobdb.ConfigurationSnapshot, error) {
	if err := configuration.ValidateTenant(tenant); err != nil {
		return jobdb.ConfigurationSnapshot{}, err
	}
	req, err := runtimeapi.NewGetTenantConfigurationRequest(r.raw.Server, tenant)
	if err != nil {
		return jobdb.ConfigurationSnapshot{}, configuration.SafeError(err)
	}
	result, _, err := r.configurationRequest(ctx, req, true)
	return result, err
}

func configurationETag(revision *string) (*string, error) {
	if revision == nil {
		return nil, nil
	}
	if !configuration.ValidateRevision(*revision) {
		return nil, jobdb.ErrInvalidConfigurationRequest
	}
	tag := configuration.ETag(*revision)
	return &tag, nil
}

func (r *Runtime) SetTenantConfigurationValue(ctx context.Context, in jobdb.SetTenantConfigurationValueRequest) (string, error) {
	limits := r.configurationLimits.WithDefaults()
	for _, err := range []error{configuration.ValidateTenant(in.TenantID), configuration.ValidateName(in.Name, limits), configuration.ValidateValue(in.Value, limits)} {
		if err != nil {
			return "", err
		}
	}
	tag, err := configurationETag(in.ExpectedRevision)
	if err != nil {
		return "", err
	}
	req, err := runtimeapi.NewSetTenantConfigurationValueRequest(r.raw.Server, in.TenantID, &runtimeapi.SetTenantConfigurationValueParams{IfMatch: tag}, runtimeapi.SetConfigurationBody{Name: in.Name, Value: in.Value})
	if err != nil {
		return "", configuration.SafeError(err)
	}
	_, revision, err := r.configurationRequest(ctx, req, false)
	return revision, err
}

func (r *Runtime) RemoveTenantConfigurationValue(ctx context.Context, in jobdb.RemoveTenantConfigurationValueRequest) (string, error) {
	if err := configuration.ValidateTenant(in.TenantID); err != nil {
		return "", err
	}
	// No configured name-size limit on removal, so lowered limits remain recoverable.
	if err := configuration.ValidateName(in.Name, jobdb.ConfigurationLimits{MaxNameBytes: len(in.Name)}); err != nil {
		return "", err
	}
	tag, err := configurationETag(in.ExpectedRevision)
	if err != nil {
		return "", err
	}
	req, err := runtimeapi.NewRemoveTenantConfigurationValueRequest(r.raw.Server, in.TenantID, &runtimeapi.RemoveTenantConfigurationValueParams{IfMatch: tag}, runtimeapi.RemoveConfigurationBody{Name: in.Name})
	if err != nil {
		return "", configuration.SafeError(err)
	}
	_, revision, err := r.configurationRequest(ctx, req, false)
	return revision, err
}

func (r *Runtime) configurationRequest(ctx context.Context, req *http.Request, read bool) (jobdb.ConfigurationSnapshot, string, error) {
	fail := func(err error) (jobdb.ConfigurationSnapshot, string, error) {
		return jobdb.ConfigurationSnapshot{}, "", configuration.SafeError(err)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	limits := r.configurationLimits.WithDefaults()
	if req.ContentLength > int64(limits.MaxRequestBytes) {
		return fail(jobdb.ErrConfigurationTooLarge)
	}
	ctx, cancel := context.WithTimeout(ctx, limits.ReadTimeout)
	defer cancel()
	req = req.WithContext(ctx)
	for _, edit := range r.raw.RequestEditors {
		if err := edit(ctx, req); err != nil {
			return fail(err)
		}
	}
	client := r.raw.Client
	if original, ok := client.(*http.Client); ok {
		clone := *original
		clone.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &clone
	}
	resp, err := client.Do(req)
	if err != nil {
		return fail(err)
	}
	defer resp.Body.Close()
	want := http.StatusNoContent
	if read {
		want = http.StatusOK
	}
	if resp.StatusCode != want {
		parts := strings.Split(req.URL.EscapedPath(), "/")
		if resp.StatusCode == http.StatusNotFound && len(parts) >= 8 && isNamedCellConfigurationPath(parts[len(parts)-8:]) {
			var body struct {
				Code string `json:"code"`
			}
			if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&body) != nil || body.Code != "configuration_target_not_found" && body.Code != "project_not_found" {
				return fail(jobdb.ErrScopedConfigurationUnsupported)
			}
			return fail(jobdb.ErrCellNotFound)
		}
		return fail(configuration.ResponseError(resp.StatusCode, resp.Body))
	}
	revision, err := configuration.ParseETag(resp.Header.Get("ETag"))
	if err != nil {
		return fail(jobdb.ErrConfigurationFailed)
	}
	if !read {
		return jobdb.ConfigurationSnapshot{}, revision, nil
	}
	var result jobdb.ConfigurationSnapshot
	if err := configuration.ReadJSON(resp.Body, limits.MaxSnapshotBytes, &result); err != nil {
		return fail(jobdb.ErrConfigurationFailed)
	}
	if result.Revision != revision {
		return fail(jobdb.ErrConfigurationFailed)
	}
	if err := configuration.ValidateSnapshot(result, limits); err != nil {
		return fail(err)
	}
	if ctx.Err() != nil {
		return fail(ctx.Err())
	}
	return result, revision, nil
}
