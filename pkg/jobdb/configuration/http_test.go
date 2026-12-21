package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"github.com/stretchr/testify/require"
)

func TestStrongETag(t *testing.T) {
	tag := ETag("cfg-0")
	got, err := ParseETag(tag)
	require.NoError(t, err)
	require.Equal(t, "cfg-0", got)
	for _, invalid := range []string{"", `*`, `W/"cfg-0"`, `"cfg-0", "cfg-1"`, `""`, `cfg-0`, ` "cfg-0"`} {
		_, err := ParseETag(invalid)
		require.ErrorIs(t, err, jobdb.ErrInvalidConfigurationRequest, "%s", invalid)
	}
}

func TestConfigurationStrictJSON(t *testing.T) {
	var target struct{ Value json.RawMessage }
	const valid = `{"value":9007199254740993123456789}`
	require.NoError(t, ReadJSON(strings.NewReader(valid), len(valid), &target))
	require.Equal(t, "9007199254740993123456789", string(target.Value))
	require.ErrorIs(t, ReadJSON(strings.NewReader(valid), len(valid)-1, &target), jobdb.ErrConfigurationTooLarge)
	for _, raw := range []string{`{"value":1,"value":2}`, `{"value":{"x":1,"x":2}}`, `{"value":1,"unknown":2}`, `{"value":1} {}`, `[]`} {
		require.ErrorIs(t, ReadJSON(strings.NewReader(raw), 256, &target), jobdb.ErrInvalidConfigurationRequest)
	}
}

func TestConfigurationErrorIdentityAndRedaction(t *testing.T) {
	tests := []struct {
		status   int
		code     string
		expected error
	}{
		{400, "", jobdb.ErrInvalidConfigurationRequest}, {403, "", jobdb.ErrConfigurationForbidden}, {404, "", jobdb.ErrCellNotFound},
		{409, "", jobdb.ErrExecutionLeaseLost}, {412, "", jobdb.ErrConfigurationRevisionMismatch}, {413, "", jobdb.ErrConfigurationTooLarge},
		{428, "", jobdb.ErrConfigurationConditionRequired}, {501, "", jobdb.ErrScopedConfigurationUnsupported}, {503, "", jobdb.ErrConfigurationUnavailable},
		{500, "configuration_read_too_large", jobdb.ErrConfigurationReadTooLarge}, {500, "unknown", jobdb.ErrConfigurationFailed},
	}
	for _, test := range tests {
		err := ResponseError(test.status, strings.NewReader(fmt.Sprintf(`{"code":%q,"message":"private backend details"}`, test.code)))
		require.ErrorIs(t, err, test.expected)
		require.NotContains(t, err.Error(), "private")
	}
	require.Same(t, jobdb.ErrConfigurationFailed, SafeError(fmt.Errorf("private backend details")))
	require.Same(t, jobdb.ErrConfigurationUnavailable, SafeError(fmt.Errorf("private transport details: %w", context.DeadlineExceeded)))
}
