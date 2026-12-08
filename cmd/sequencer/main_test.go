package main

import (
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func execute(args ...string) error {
	cmd := newRootCmd()
	cmd.SetArgs(args)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	return cmd.Execute()
}

func TestHelloWorldPipeline(t *testing.T) {
	require.NoError(t, execute("task", "run", "../../examples/simple-hello-world/pipeline.yaml"))
}

func TestTaskRun_TooManyArgs(t *testing.T) {
	require.Error(t, execute("task", "run", "a.yaml", "b.yaml"))
}

func TestPlaceholders(t *testing.T) {
	for _, noun := range []string{"task", "decision", "spec", "epic"} {
		err := execute(noun, "list")
		require.Error(t, err, noun)
		assert.Contains(t, err.Error(), "not implemented", noun)
	}
}
