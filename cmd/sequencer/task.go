package main

import (
	"fmt"
	"path/filepath"

	"github.com/kostis-codefresh/sequencer/pkg/engine"
	"github.com/kostis-codefresh/sequencer/pkg/spec"
	"github.com/spf13/cobra"
)

const defaultPipelineFile = "pipeline.yaml"

func newTaskCmd() *cobra.Command {
	cmd := newResourceCmd("task", "tasks", "Run and manage tasks")
	cmd.AddCommand(newTaskRunCmd())
	return cmd
}

func newTaskRunCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "run [pipeline-file]",
		Short: "Run the tasks of a pipeline file (default " + defaultPipelineFile + ")",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			path := defaultPipelineFile
			if len(args) == 1 {
				path = args[0]
			}
			return runPipeline(path)
		},
	}
}

func runPipeline(path string) error {
	s, err := spec.Load(path)
	if err != nil {
		return err
	}
	if err := s.Validate(); err != nil {
		return fmt.Errorf("invalid pipeline %s: %w", path, err)
	}
	if err := engine.Run(s, filepath.Dir(path)); err != nil {
		return fmt.Errorf("pipeline %s failed: %w", path, err)
	}
	return nil
}
