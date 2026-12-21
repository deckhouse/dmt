package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/dmt/internal/flags"
)

func TestRunLintMultiple(t *testing.T) {
	// Test with empty directories list
	err := runLintMultiple(t.Context(), []string{})
	require.NoError(t, err, "Should handle empty directories list")

	// Test with single directory
	err = runLintMultiple(t.Context(), []string{"."})
	require.NoError(t, err, "Should handle single directory")

	// Test with multiple directories
	err = runLintMultiple(t.Context(), []string{".", "."})
	require.NoError(t, err, "Should handle multiple directories")
}

func TestLintMatrixFlags(t *testing.T) {
	oldMatrix, oldLimit := flags.Matrix, flags.MatrixLimit

	t.Cleanup(func() { flags.Matrix, flags.MatrixLimit = oldMatrix, oldLimit })

	lint := flags.InitLintFlagSet()

	require.False(t, flags.Matrix)
	require.Equal(t, 100, flags.MatrixLimit)
	require.NoError(t, lint.Parse([]string{"--matrix", "--matrix-limit", "5"}))
	require.True(t, flags.Matrix)
	require.Equal(t, 5, flags.MatrixLimit)
}
