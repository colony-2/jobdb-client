package workflow

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/colony-2/jobdb/pkg/jobdb"
	"github.com/stretchr/testify/require"
)

type interludePageReader struct {
	jobdb.InterludeReader
	page  jobdb.InterludePage
	reads int
}

func (reader *interludePageReader) ListInterludes(context.Context, jobdb.ListInterludesRequest) (jobdb.InterludePage, error) {
	reader.reads++
	return reader.page, nil
}

func TestInterludeListenerRejectsWholeInvalidPage(t *testing.T) {
	invalidCursor := int64(3)
	for _, test := range []struct {
		name           string
		secondSequence int64
		nextAfter      *int64
	}{
		{name: "invalid continuation", secondSequence: 2, nextAfter: &invalidCursor},
		{name: "invalid sequence in filtered entry", secondSequence: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				reader := &interludePageReader{page: jobdb.InterludePage{
					Through:   3,
					NextAfter: test.nextAfter,
					Comments: []jobdb.Interlude{
						{Sequence: 1, Audience: jobdb.InterludeInformTask},
						{Sequence: test.secondSequence, Audience: jobdb.InterludeHumanOnly},
					},
				}}
				subscription := &TaskInterludeSubscription{comments: &taskComments{
					api: reader, invocation: context.Background(), lease: &fakeExecutionLease{leaseID: "lease"},
				}}
				var delivered []int64
				stop, err := subscription.Listen(t.Context(), func(_ context.Context, item jobdb.Interlude) error {
					delivered = append(delivered, item.Sequence)
					return nil
				})
				require.NoError(t, err)
				defer stop()
				synctest.Wait()
				require.Equal(t, 1, reader.reads)
				require.Empty(t, delivered)
			})
		})
	}
}
