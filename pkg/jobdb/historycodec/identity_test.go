package historycodec

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"github.com/stretchr/testify/require"
)

func TestFrozenExecutionIdentities(t *testing.T) {
	raw, err := os.ReadFile("testdata/identity-fe80300f.json")
	require.NoError(t, err)
	var vectors []struct {
		Record   json.RawMessage
		Identity string
	}
	require.NoError(t, json.Unmarshal(raw, &vectors))
	require.NotEmpty(t, vectors)
	for _, vector := range vectors {
		record, err := jobdb.DecodeExecutionRecord(vector.Record)
		require.NoError(t, err)
		actual, err := ExecutionIdentity(record)
		require.NoError(t, err, "%s %s", record.Kind, record.ID)
		require.Equal(t, vector.Identity, actual, "%s %s", record.Kind, record.ID)
	}
}

func TestDecodeExecutionPrefix(t *testing.T) {
	records, err := DecodeExecutionPrefix(`[{"first":1},{"second":2}]`)
	require.NoError(t, err)
	require.Equal(t, []json.RawMessage{json.RawMessage(`{"first":1}`), json.RawMessage(`{"second":2}`)}, records)
	records, err = DecodeExecutionPrefix("")
	require.NoError(t, err)
	require.Nil(t, records)
	_, err = DecodeExecutionPrefix(`[{`)
	require.ErrorContains(t, err, "invalid execution prefix")
}
