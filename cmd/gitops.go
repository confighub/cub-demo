package cmd

import (
	"fmt"
	"io/fs"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/confighub/cub-demo/internal/gitops"
	"github.com/confighub/cub-demo/internal/scenario"
)

func newGitopsCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "gitops",
		Short: "The same fleet as a GitOps repository: write it, check it against the org",
		Long: `The GitOps rendition of a scenario: the repository a platform team keeps
today, Helm charts and Kustomize overlays wired up by Argo CD, holding the
fleet "cub demo up" seeds into ConfigHub. Every cluster directory renders to
the manifests that cluster's deployment spaces hold, which "verify" checks.
See docs/gitops-export.md in the cub-demo repository.`,
	}
	c.AddCommand(newGitopsExportCmd(), newGitopsVerifyCmd())
	return c
}

func gitopsAssets() (fs.FS, error) {
	return fs.Sub(assets, "manifests/gitops")
}

func newGitopsExportCmd() *cobra.Command {
	var noHistory bool
	c := &cobra.Command{
		Use:   "export [<scenario>] <dir>",
		Short: "Write the scenario as a GitOps repository",
		Long: `Write <dir> as the GitOps repository of a scenario: an embedded scenario
name or a path to a scenario file, or, unnamed, the demo installed in the
active org. The directory gets a git history ending at the scenario's opening
state, unless --no-history asks for the files alone.`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var m *scenario.Model
			var b *scenario.Bundle
			var err error
			dir := args[len(args)-1]
			if len(args) == 2 {
				m, b, err = loadDefinition(args[0])
			} else {
				if err = ensureClient(cmd, args); err != nil {
					return err
				}
				m, b, err = loadInstalled()
			}
			if err != nil {
				return err
			}
			sub, err := gitopsAssets()
			if err != nil {
				return err
			}
			return gitops.Export(sub, b, m, gitops.Options{Dir: dir, History: !noHistory, Out: os.Stdout})
		},
	}
	c.Flags().BoolVar(&noHistory, "no-history", false, "write the files only, no git repository")
	return c
}

func newGitopsVerifyCmd() *cobra.Command {
	var verbose bool
	c := &cobra.Command{
		Use:   "verify <dir>",
		Short: "Render every cluster directory and compare it with the org",
		Long: `Render each clusters/<cluster>/<component> directory of an exported
repository the way Argo CD would (kustomize build --enable-helm) and compare
the resources with the units of that deployment space in the active org. Run
it against an org at the scenario's opening state ("cub demo reset"); plays
and promotions move the org away from what the repository holds.`,
		Args:              cobra.ExactArgs(1),
		PersistentPreRunE: ensureClient,
		RunE: func(cmd *cobra.Command, args []string) error {
			m, _, err := loadInstalled()
			if err != nil {
				return err
			}
			fetch := func(space string) (map[string][]byte, error) {
				sp, err := cub.SpaceBySlug(space)
				if err != nil {
					return nil, err
				}
				if sp == nil {
					return nil, fmt.Errorf("space %s does not exist in the org", space)
				}
				units, err := cub.ListUnits(sp.SpaceID, "")
				if err != nil {
					return nil, err
				}
				out := map[string][]byte{}
				for _, u := range units {
					data, err := cub.DownloadUnitData(u.SpaceID, u.UnitID)
					if err != nil {
						return nil, fmt.Errorf("unit %s: %w", u.Slug, err)
					}
					out[u.Slug] = data
				}
				return out, nil
			}
			results, err := gitops.Verify(args[0], m, fetch)
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(os.Stdout, 2, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "CLUSTER\tCOMPONENT\tRESOURCES\tRESULT")
			ok := 0
			for _, r := range results {
				switch {
				case r.Err != nil:
					fmt.Fprintf(tw, "%s\t%s\t\terror: %v\n", r.Cluster, r.Component, firstLine(r.Err.Error()))
				case len(r.Diffs) > 0:
					fmt.Fprintf(tw, "%s\t%s\t%d\t%d differences\n", r.Cluster, r.Component, r.Rendered, len(r.Diffs))
				default:
					ok++
					fmt.Fprintf(tw, "%s\t%s\t%d\tsame\n", r.Cluster, r.Component, r.Rendered)
				}
			}
			tw.Flush()
			for _, r := range results {
				if r.Err != nil && verbose {
					fmt.Printf("\n%s/%s:\n%v\n", r.Cluster, r.Component, r.Err)
				}
				if len(r.Diffs) > 0 {
					fmt.Printf("\n%s/%s (space %s):\n", r.Cluster, r.Component, r.Space)
					for _, d := range r.Diffs {
						fmt.Println("  " + d)
					}
				}
			}
			fmt.Printf("\n%d of %d cluster directories render to what the org holds\n", ok, len(results))
			if ok != len(results) {
				return fmt.Errorf("the repository and the org differ")
			}
			return nil
		},
	}
	c.Flags().BoolVarP(&verbose, "verbose", "v", false, "print full render errors")
	return c
}

func firstLine(s string) string {
	for i, r := range s {
		if r == '\n' {
			return s[:i]
		}
	}
	return s
}
