package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func testRoot() *cobra.Command {
	root := &cobra.Command{Use: "test", SilenceUsage: true}
	RegisterRemoteAdmin(root)
	return root
}

func TestRegisterRemoteAdminPreservesProjectGroup(t *testing.T) {
	root := &cobra.Command{Use: "jobdb"}
	project := &cobra.Command{Use: "project", Short: "original help"}
	installation := &cobra.Command{Use: "installation"}
	downstream := &cobra.Command{Use: "downstream"}
	project.AddCommand(installation, downstream)
	root.AddCommand(project)
	RegisterRemoteAdmin(root)
	require.Same(t, project, installation.Parent())
	require.Same(t, project, downstream.Parent())
	require.Equal(t, "original help", project.Short)
	for _, name := range []string{"create", "get", "list", "delete"} {
		child, _, err := root.Find([]string{"project", name})
		require.NoError(t, err)
		require.Equal(t, name, child.Name())
		require.Same(t, project, child.Parent())
	}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.EscapedPath() != "/v1/projects/project-id" {
			t.Errorf("unexpected request: %s %s", request.Method, request.URL)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"id":"project-id"}`)
	}))
	defer server.Close()
	root.SetOut(io.Discard)
	root.SetArgs([]string{"project", "get", "project-id", "-u", server.URL})
	require.NoError(t, root.Execute())
}
