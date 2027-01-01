package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	clientcli "github.com/colony-2/jobdb-client/pkg/jobdb/cli"
	servercli "github.com/colony-2/jobdb/pkg/jobdb/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	root := servercli.NewServerRootCmd("jobdb")
	clientcli.RegisterRemoteAdmin(root)
	if err := root.ExecuteContext(ctx); err != nil {
		log.Fatal(err)
	}
}
