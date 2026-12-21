package remote

import (
	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"github.com/colony-2/jobdb-client/pkg/jobdb/internal/runtimeapi"
)

func fromAPIPrerequisites(prereqs *[]runtimeapi.JobPrerequisite) []jobdb.JobPrerequisite {
	if prereqs == nil {
		return nil
	}
	out := make([]jobdb.JobPrerequisite, 0, len(*prereqs))
	for _, prereq := range *prereqs {
		out = append(out, jobdb.JobPrerequisite{
			Condition: jobdb.JobPrereqCondition(prereq.Condition),
			JobID:     prereq.JobId,
		})
	}
	return out
}
