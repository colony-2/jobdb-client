package remote

import (
	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"time"
)

func delegationChapter(ordinal int64) jobdb.Chapter {
	return jobdb.Chapter{Ordinal: ordinal, TaskType: "task", CreatedAt: time.Now().UTC(), Body: jobdb.TaskAttemptOutcomeChapter{Outcome: jobdb.ApplicationOutputOutcome{Output: jobdb.ApplicationOutputBytes{Data: []byte(`{"ok":true}`)}}}}
}
