package remote

import "github.com/colony-2/jobdb/pkg/jobdb"

var (
	_ jobdb.ConsumerRuntime           = (*Runtime)(nil)
	_ jobdb.ExecutionProvenanceReader = (*Runtime)(nil)
	_ jobdb.CellRestoreRuntime        = (*Runtime)(nil)
	_ jobdb.CellConfigurationAdmin    = (*Runtime)(nil)
	_ jobdb.CellSecretAdmin           = (*Runtime)(nil)
	_ jobdb.InterludeReader           = (*Runtime)(nil)
	_ jobdb.ConfigurationAdmin        = (*Runtime)(nil)
	_ jobdb.JobDeletionRuntime        = (*Runtime)(nil)
	_ jobdb.JobMetadataRuntime        = (*Runtime)(nil)
	_ jobdb.JobSchemaRegistry         = (*Runtime)(nil)
	_ jobdb.LeaseDelegator            = (*Runtime)(nil)
	_ jobdb.ProjectCatalog            = (*Runtime)(nil)
	_ jobdb.ExecutionLease            = (*remoteExecutionLease)(nil)
	_ jobdb.RenewableExecutionLease   = (*remoteExecutionLease)(nil)
	_ jobdb.JobMetadataLease          = (*remoteExecutionLease)(nil)
	_ jobdb.ResourceBackoffLease      = (*remoteExecutionLease)(nil)
)
