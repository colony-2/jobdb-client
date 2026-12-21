package jobdb

import (
	"context"
	"encoding/json"
	"errors"
)

var (
	ErrConfigurationForbidden         = errors.New("configuration access forbidden")
	ErrConfigurationConditionRequired = errors.New("configuration revision required")
	ErrScopedConfigurationUnsupported = errors.New("scoped configuration is unsupported")
)

type TenantConfigurationAction string

const (
	TenantConfigurationRead   TenantConfigurationAction = "read"
	TenantConfigurationSet    TenantConfigurationAction = "set"
	TenantConfigurationRemove TenantConfigurationAction = "remove"
)

type SetCellConfigurationValueRequest struct {
	CellKey
	Name             string
	Value            json.RawMessage
	ExpectedRevision string
}

type RemoveCellConfigurationValueRequest struct {
	CellKey
	Name             string
	ExpectedRevision string
}

// CellConfigurationAdmin operates on local overrides by immutable cell ID.
// The returned revision is local to the cell, not its effective configuration.
type CellConfigurationAdmin interface {
	GetCellConfiguration(context.Context, CellKey) (ConfigurationSnapshot, error)
	SetCellConfigurationValue(context.Context, SetCellConfigurationValueRequest) (string, error)
	RemoveCellConfigurationValue(context.Context, RemoveCellConfigurationValueRequest) (string, error)
}
