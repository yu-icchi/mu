package action

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInput(t *testing.T) {
	t.Setenv("INPUT_CONFIG_PATH", ".github/mu.yaml")
	assert.Equal(t, ".github/mu.yaml", Input("config_path"))
	assert.Equal(t, ".github/mu.yaml", Input("config path"))
	// Input leaves the environment as it is.
	assert.Equal(t, ".github/mu.yaml", os.Getenv("INPUT_CONFIG_PATH"))
}

func TestTakeInput(t *testing.T) {
	t.Setenv("INPUT_GITHUB_TOKEN", "test-token")
	assert.Equal(t, "test-token", TakeInput("github_token"))
	_, ok := os.LookupEnv("INPUT_GITHUB_TOKEN")
	assert.False(t, ok, "child processes must not inherit the token")
	assert.Empty(t, TakeInput("github_token"))
}

func TestAction_AddStepSummary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "summary.md")
	t.Setenv("GITHUB_STEP_SUMMARY", path)
	a := New(io.Discard)
	// Longer than the lines that bufio.Scanner reads.
	long := strings.Repeat("x", 100_000)
	require.NoError(t, a.AddStepSummary("## mu plan\n"+long+"\nPlan: 1 to add\n"))
	require.NoError(t, a.AddStepSummary("without a newline at the end"))
	require.NoError(t, a.AddStepSummary("last"))

	summary, err := os.ReadFile(path)
	require.NoError(t, err)
	expect := "## mu plan\n" + long + "\nPlan: 1 to add\nwithout a newline at the end\nlast\n"
	assert.Equal(t, expect, string(summary))
}

func TestEscapeData(t *testing.T) {
	assert.Equal(t, "100%25 of%0Atwo%0D%0Alines", escapeData("100% of\ntwo\r\nlines"))
}
