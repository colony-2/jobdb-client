package remote

import (
	"context"
	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"github.com/colony-2/jobdb-client/pkg/jobdb/configuration"
	"github.com/colony-2/jobdb-client/pkg/jobdb/internal/runtimeapi"
)

var _ jobdb.CellConfigurationAdmin = (*Runtime)(nil)

// GetNamedCellConfiguration reads one local or effective snapshot through the admin API.
func (r *Runtime) GetNamedCellConfiguration(ctx context.Context, tenant, name string, localOnly bool) (jobdb.ConfigurationSnapshot, error) {
	if configuration.ValidateTenant(tenant) != nil || jobdb.ValidateCellName(name) != nil {
		return jobdb.ConfigurationSnapshot{}, jobdb.ErrInvalidConfigurationRequest
	}
	params := &runtimeapi.GetNamedCellConfigurationParams{}
	if localOnly {
		local := runtimeapi.GetNamedCellConfigurationParamsViewLocal
		params.View = &local
	}
	req, err := runtimeapi.NewGetNamedCellConfigurationRequest(r.raw.Server, tenant, name, params)
	if err != nil {
		return jobdb.ConfigurationSnapshot{}, configuration.SafeError(err)
	}
	snapshot, _, err := r.configurationRequest(ctx, req, true)
	return snapshot, err
}

func (r *Runtime) GetCellConfiguration(ctx context.Context, key jobdb.CellKey) (jobdb.ConfigurationSnapshot, error) {
	req, err := runtimeapi.NewGetCellConfigurationRequest(r.raw.Server, key.TenantID, key.CellID)
	if err != nil {
		return jobdb.ConfigurationSnapshot{}, configuration.SafeError(err)
	}
	result, _, err := r.configurationRequest(ctx, req, true)
	return result, err
}

func (r *Runtime) SetCellConfigurationValue(ctx context.Context, in jobdb.SetCellConfigurationValueRequest) (string, error) {
	if err := configuration.ValidateValue(in.Value, r.configurationLimits); err != nil {
		return "", err
	}
	tag, err := configurationETag(&in.ExpectedRevision)
	if in.ExpectedRevision == "" {
		return "", jobdb.ErrConfigurationConditionRequired
	}
	if err != nil {
		return "", err
	}
	req, err := runtimeapi.NewSetCellConfigurationValueRequest(r.raw.Server, in.TenantID, in.CellID, &runtimeapi.SetCellConfigurationValueParams{IfMatch: tag}, runtimeapi.SetConfigurationBody{Name: in.Name, Value: in.Value})
	if err != nil {
		return "", configuration.SafeError(err)
	}
	_, revision, err := r.configurationRequest(ctx, req, false)
	return revision, err
}

func (r *Runtime) RemoveCellConfigurationValue(ctx context.Context, in jobdb.RemoveCellConfigurationValueRequest) (string, error) {
	if in.ExpectedRevision == "" {
		return "", jobdb.ErrConfigurationConditionRequired
	}
	tag, err := configurationETag(&in.ExpectedRevision)
	if err != nil {
		return "", err
	}
	req, err := runtimeapi.NewRemoveCellConfigurationValueRequest(r.raw.Server, in.TenantID, in.CellID, &runtimeapi.RemoveCellConfigurationValueParams{IfMatch: tag}, runtimeapi.RemoveConfigurationBody{Name: in.Name})
	if err != nil {
		return "", configuration.SafeError(err)
	}
	_, revision, err := r.configurationRequest(ctx, req, false)
	return revision, err
}
