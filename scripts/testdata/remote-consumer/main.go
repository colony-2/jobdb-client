package main

import (
	"log"

	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"github.com/colony-2/jobdb-client/pkg/jobdb/runtime/remote"
	"github.com/colony-2/jobdb-client/pkg/workflow"
)

func builderFor(endpoint string) (*workflow.EngineBuilder, error) {
	runtime, err := remote.New(endpoint, nil)
	if err != nil {
		return nil, err
	}
	var contract jobdb.ConsumerRuntime = runtime
	return workflow.NewEngineBuilder().WithRuntime(contract), nil
}

func main() {
	if _, err := builderFor("http://127.0.0.1:9047"); err != nil {
		log.Fatal(err)
	}
}
