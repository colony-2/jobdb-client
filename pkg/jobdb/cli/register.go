package cli

import "github.com/spf13/cobra"

// RegisterRemoteAdmin adds remote administration to root without replacing its project group.
func RegisterRemoteAdmin(root *cobra.Command) {
	projects := newProjectsCmd()
	for _, existing := range root.Commands() {
		if existing.Name() == projects.Name() {
			if existing.PersistentFlags().Lookup("url") == nil {
				existing.PersistentFlags().AddFlag(projects.PersistentFlags().Lookup("url"))
			}
			children := projects.Commands()
			projects.RemoveCommand(children...)
			existing.AddCommand(children...)
			projects = nil
			break
		}
	}
	if projects != nil {
		root.AddCommand(projects)
	}
	root.AddCommand(newCellCmd(), newSecretsCmd(), newConfigurationCmd(), newJobsCmd(), newDependencyWaitsCmd())
}
