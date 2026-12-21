package cli

import (
	"encoding/json"
	"fmt"
	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"github.com/colony-2/jobdb-client/pkg/jobdb/runtime/remote"
	"github.com/segmentio/ksuid"
	"github.com/spf13/cobra"
	"net/http"
	"os"
	"strings"
)

// --tenant remains an input alias. Separate values let us reject conflicting
// selectors before issuing any HTTP request, independently of argument order.
func addProjectSelector(cmd *cobra.Command, tenant *string, persistent bool) {
	var project string
	flags := cmd.Flags()
	if persistent {
		flags = cmd.PersistentFlags()
	}
	flags.StringVar(&project, "project", "", "immutable project ID (required)")
	flags.StringVarP(tenant, "tenant", "t", "", "compatibility alias for --project")
	check := func(c *cobra.Command, _ []string) error {
		p, t := c.Flags().Changed("project"), c.Flags().Changed("tenant")
		if !p && !t {
			p = c.InheritedFlags().Changed("project")
			t = c.InheritedFlags().Changed("tenant")
		}
		if p && t && project != *tenant {
			return fmt.Errorf("--project and --tenant select different IDs")
		}
		if p {
			*tenant = project
		}
		return nil
	}
	if persistent {
		cmd.PersistentPreRunE = check
	} else {
		cmd.PreRunE = check
	}
}

func newProjectsCmd() *cobra.Command {
	defaultURL := "http://127.0.0.1:9047"
	root := &cobra.Command{Use: "project", Short: "Manage stable project identities", Args: cobra.NoArgs}
	root.PersistentFlags().StringP("url", "u", defaultURL, "JobDB API server base URL")
	client := func(cmd *cobra.Command) (*remote.Runtime, error) {
		baseURL, err := cmd.Flags().GetString("url")
		if err != nil {
			return nil, err
		}
		return remote.NewProjectRuntime(strings.TrimRight(baseURL, "/"), &http.Client{Transport: configurationAuthTransport{token: os.Getenv("JOBDB_BEARER_TOKEN")}})
	}
	var requestID, description, metadata string
	create := &cobra.Command{Use: "create NAME", Short: "Create a project with an immutable ID", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if requestID == "" {
			requestID = ksuid.New().String()
			fmt.Fprintf(cmd.ErrOrStderr(), "Request ID: %s (reuse this ID if the result is uncertain)\n", requestID)
		}
		rt, e := client(cmd)
		if e != nil {
			return e
		}
		r, e := rt.CreateProject(cmd.Context(), jobdb.CreateProjectRequest{RequestID: requestID, Name: args[0], Description: description, Metadata: json.RawMessage(metadata)})
		if e != nil {
			return e
		}
		_, e = cmd.OutOrStdout().Write(append(r.Body, '\n'))
		return e
	}}
	create.Flags().StringVar(&requestID, "request-id", "", "stable creation retry ID; save and reuse it across uncertain results")
	create.Flags().StringVar(&description, "description", "", "creation description")
	create.Flags().StringVar(&metadata, "metadata", "{}", "creation metadata JSON object")
	get := &cobra.Command{Use: "get PROJECT_ID", Short: "Get a project by its immutable ID", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		rt, e := client(cmd)
		if e != nil {
			return e
		}
		p, e := rt.GetProject(cmd.Context(), args[0])
		if e != nil {
			return e
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(p)
	}}
	var name, pageToken string
	var pageSize int
	list := &cobra.Command{Use: "list", Short: "List active projects; names are discovery filters", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		rt, e := client(cmd)
		if e != nil {
			return e
		}
		p, e := rt.ListProjects(cmd.Context(), jobdb.ListProjectsRequest{Name: name, PageToken: pageToken, PageSize: pageSize})
		if e != nil {
			return e
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(p)
	}}
	list.Flags().StringVar(&name, "name", "", "exact creation name")
	list.Flags().StringVar(&pageToken, "page-token", "", "opaque continuation token")
	list.Flags().IntVar(&pageSize, "page-size", 50, "maximum projects (1–200)")
	var etag string
	remove := &cobra.Command{Use: "delete PROJECT_ID", Short: "Delete a provably unused project using its current ETag", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		rt, e := client(cmd)
		if e != nil {
			return e
		}
		return rt.DeleteProject(cmd.Context(), jobdb.DeleteProjectRequest{ID: args[0], IfMatch: etag})
	}}
	remove.Flags().StringVar(&etag, "if-match", "", "quoted project revision (required)")
	root.AddCommand(create, get, list, remove)
	return root
}

func shapeForCLI(v any) string {
	switch v.(type) {
	case jobdb.DependencyWaitInfo:
		return "DependencyWaitInfo"
	case jobdb.ListDependencyWaitsResponse:
		return "ListDependencyWaitsResponse"
	case jobdb.ListJobsResponse:
		return "ListJobsResponse"
	}
	return ""
}
