package main

import (
	"os"

	clientcli "github.com/colony-2/jobdb-client/pkg/jobdb/cli"
	servercli "github.com/colony-2/jobdb/pkg/jobdb/cli"
	"github.com/spf13/cobra"
)

func combinedRoot() *cobra.Command {
	root := servercli.NewServerRootCmd("jobdb")
	clientcli.RegisterRemoteAdmin(root)
	return root
}

func main() {
	if err := combinedRoot().Execute(); err != nil {
		os.Exit(1)
	}
}
