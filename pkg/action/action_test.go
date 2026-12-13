package action

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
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
