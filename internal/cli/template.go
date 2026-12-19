package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/scaffold"
	"github.com/spf13/cobra"
)

type templateRenderOut struct {
	Dir   string   `json:"dir"`
	Files []string `json:"files"`
}

func newTemplateCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "template", Short: "Work with driver templates"}
	var opts newOpts
	var name string
	render := &cobra.Command{
		Use:   "render <out>",
		Short: "Render a driver template into a test directory",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := filepath.Abs(args[0])
			if err != nil {
				return err
			}
			if name == "" {
				name = filepath.Base(dir)
			}
			builtins, err := templateBuiltins(name, time.Now())
			if err != nil {
				return clierr.WithCode(clierr.Wrap(err, "invalid template project name", "pass a name containing letters or digits with --name"), codeUsage)
			}
			src, err := scaffold.ParseSource(opts.repo)
			if err != nil {
				return clierr.WithCode(err, codeUsage)
			}
			tmpl, err := fetchTemplate(cmd.Context(), textOut(cmd), src, opts.template)
			if err != nil {
				return err
			}
			vars, err := templateVars(tmpl, builtins, opts)
			if err != nil {
				return err
			}
			files, err := scaffold.Render(tmpl.Files, tmpl.Manifest.Files, vars)
			if err != nil {
				return clierr.WithCode(clierr.Wrap(err, "the template couldn't be rendered", "check the template source and answers"), codeFailed)
			}
			if err := scaffold.Write(dir, files); err != nil {
				return err
			}
			doc := templateRenderOut{Dir: dir, Files: make([]string, 0, len(files))}
			for _, file := range files {
				doc.Files = append(doc.Files, file.Path)
			}
			return emit(cmd, doc, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "Rendered %d files into %s\n", len(files), dir)
				return err
			})
		},
	}
	addTemplateFlags(render, &opts)
	render.Flags().StringVar(&name, "name", "", "project name used for built-in variables (defaults to the output directory name)")
	cmd.AddCommand(render)
	return cmd
}
