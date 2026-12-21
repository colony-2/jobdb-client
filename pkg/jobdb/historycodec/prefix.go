package historycodec

import (
	"encoding/json"

	"github.com/colony-2/jobdb-client/pkg/internal/executionmeta"
)

const ExecutionPrefixKey = executionmeta.Key

func DecodeExecutionPrefix(raw string) ([]json.RawMessage, error) { return executionmeta.Decode(raw) }
