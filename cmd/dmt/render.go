/*
Copyright 2026 Flant JSC

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package main

import (
	"errors"
	"fmt"
	"os"
	"runtime/debug"

	"github.com/spf13/cobra"

	"github.com/deckhouse/dmt/internal/inventorycmd"
	"github.com/deckhouse/dmt/internal/rendercmd"
	"github.com/deckhouse/dmt/internal/renderpipeline"
)

type renderFlags struct {
	output, scenarios string
	limit             int
	require           bool
}

func (f *renderFlags) register(cmd *cobra.Command) {
	flags := cmd.Flags()

	flags.StringVarP(&f.output, "output", "o", "", "parent directory for output (defaults to each module root)")
	flags.IntVar(&f.limit, "matrix-limit", 100, "automatic variants per edition including default, excluding mandatory profiles and scenarios (setting this disables adaptive extension)")
	flags.StringVar(&f.scenarios, "scenarios", "", "YAML file with additional named values and capabilities")
	flags.BoolVar(&f.require, "require-coverage", false, "fail unless every template branch outcome is confirmed")
}

func (f renderFlags) options() (renderpipeline.Options, error) {
	if f.limit < 1 {
		return renderpipeline.Options{}, errors.New("--matrix-limit must be positive")
	}

	scenarios, err := renderpipeline.LoadScenarios(f.scenarios)
	if err != nil {
		return renderpipeline.Options{}, fmt.Errorf("load scenarios: %w", err)
	}

	return renderpipeline.Options{Limit: f.limit, Scenarios: scenarios, RequireCoverage: f.require}, nil
}

func moduleDir(args []string) string {
	if len(args) > 0 {
		return args[0]
	}

	return "."
}

func newRenderCommand() *cobra.Command {
	var (
		f                 renderFlags
		matrix, inventory bool
	)

	cmd := &cobra.Command{
		Use:          "render [module-path]",
		Short:        "Render Deckhouse module templates",
		Long:         "Render modules from OpenAPI values under rendered/. With -o, group by module and edition. With --matrix, also separate variants and write coverage.json.",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !matrix {
				for _, flag := range []string{"matrix-limit", "scenarios", "require-coverage", "inventory"} {
					if cmd.Flags().Changed(flag) {
						return fmt.Errorf("--%s requires --matrix", flag)
					}
				}

				return rendercmd.Render(moduleDir(args), f.output)
			}

			opts, err := f.options()
			if err != nil {
				return err
			}

			if inventory {
				opts.Adaptive = !cmd.Flags().Changed("matrix-limit")
				return inventorycmd.RunCombined(cmd.Context(), moduleDir(args), f.output, opts)
			}

			// Parallel Helm renders allocate short-lived chart and YAML trees.
			// Start the next collection earlier, only for this CLI command.
			if _, configured := os.LookupEnv("GOGC"); !configured {
				previous := debug.SetGCPercent(70)
				defer debug.SetGCPercent(previous)
			}

			return rendercmd.Run(cmd.Context(), moduleDir(args), f.output, &opts)
		},
	}
	f.register(cmd)
	cmd.Flags().BoolVar(&inventory, "inventory", false, "also collect all inventory sections (requires --matrix)")
	cmd.Flags().BoolVar(&matrix, "matrix", false, "render OpenAPI variants and Deckhouse profiles for each edition")

	return cmd
}

func newInventoryCommand() *cobra.Command {
	var (
		f         renderFlags
		only      []string
		format    string
		projected bool
	)

	cmd := &cobra.Command{
		Use:          "inventory [module-path]",
		Short:        "Collect module resources and metadata across render variants under inventory/",
		Long:         "Collect inventory using the smallest verified set of inputs per edition. Use the ordinary matrix when template dependencies are uncertain or the projection exceeds the budget.",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if format != "json" {
				return fmt.Errorf("unsupported inventory format %q (expected json)", format)
			}

			opts, err := f.options()
			if err != nil {
				return err
			}

			opts.ProjectInventory = projected
			opts.Adaptive = !cmd.Flags().Changed("matrix-limit") && !projected

			return inventorycmd.Run(cmd.Context(), moduleDir(args), f.output, opts, only)
		},
	}
	f.register(cmd)
	cmd.Flags().BoolVar(&projected, "projected", false, "require a reduced Cartesian inventory sweep")
	// Accept the original strict projection flag for existing scripts.
	cmd.Flags().Lookup("projected").Hidden = true
	cmd.Flags().StringSliceVar(&only, "only", nil, "sections to include (resources,alerts,rbac,webInterfaces,networkPolicies,securityPolicyExceptions,persistentVolumes,images)")
	cmd.Flags().StringVar(&format, "format", "json", "report format")

	return cmd
}
