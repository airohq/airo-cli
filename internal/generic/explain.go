package generic

import (
	"github.com/spf13/cobra"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/cli-runtime/pkg/genericiooptions"
	"k8s.io/kubectl/pkg/cmd/explain"
	cmdutil "k8s.io/kubectl/pkg/cmd/util"
)

// NewExplainCommand uses kubectl's schema lookup and formatting with airo's
// streams and error handling.
func NewExplainCommand(flags *genericclioptions.ConfigFlags) *cobra.Command {
	f := explain.NewExplainFlags(genericiooptions.IOStreams{})
	cmd := &cobra.Command{
		Use:     "explain KIND[.FIELD...]",
		Short:   "Show the fields of a resource kind",
		Long:    "Read a kind's field descriptions from the cluster. Run airo api-resources\nto list the available kinds.",
		Example: "  airo explain agent\n  airo explain agent.spec.harnessRef\n  airo explain agent.spec --recursive --max-depth=2",
		Args:    cobra.ExactArgs(1),
		ValidArgsFunction: FirstArg(func(prefix string) []string {
			if !PrepareCompletion(flags) {
				return nil
			}
			all, _ := resources(flags)
			var names []string
			for _, r := range all {
				names = append(names, r.api.Name)
				if r.api.SingularName != "" {
					names = append(names, r.api.SingularName)
				}
			}
			return WithPrefix(names, prefix)
		}),
		RunE: func(cmd *cobra.Command, args []string) error {
			f.IOStreams = genericiooptions.IOStreams{In: cmd.InOrStdin(), Out: cmd.OutOrStdout(), ErrOut: cmd.ErrOrStderr()}
			o, err := f.ToOptions(cmdutil.NewFactory(flags), cmd.Root().Name(), args)
			if err != nil {
				return err
			}
			if err := o.Validate(); err != nil {
				return err
			}
			return o.Run()
		},
	}
	f.AddFlags(cmd)
	CompleteFlag(cmd, "output", func(prefix string) []string {
		return WithPrefix([]string{"plaintext", "plaintext-openapiv2"}, prefix)
	})
	return cmd
}
