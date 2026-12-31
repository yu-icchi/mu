package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/yu-icchi/mu/pkg/app"
)

// GitHub sends the signals of a cancelled run only to the process that it started, the shell. mu gets
// them only if it takes the place of the shell. As a child, it would be killed together with
// Terraform, and leave the state lock and the in-progress label.
func TestAction_muReplacesTheShell(t *testing.T) {
	file, err := os.ReadFile("action.yaml")
	require.NoError(t, err)
	var action struct {
		Runs struct {
			Steps []struct {
				ID  string `yaml:"id"`
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"runs"`
	}
	require.NoError(t, yaml.Unmarshal(file, &action))
	const binary = "/usr/local/bin/mu"
	var run string
	for _, step := range action.Runs.Steps {
		if step.ID == "mu" {
			run = step.Run
		}
	}
	require.Contains(t, run, binary)

	dir := t.TempDir()
	mu, script := filepath.Join(dir, "mu"), filepath.Join(dir, "step.sh")
	require.NoError(t, os.WriteFile(mu, []byte("#!/bin/sh\necho $$\n"), 0o700)) //nolint:gosec // It has to be executable.
	require.NoError(t, os.WriteFile(script, []byte(strings.ReplaceAll(run, binary, mu)), 0o600))
	// This is how GitHub runs a step with shell: bash.
	var out strings.Builder
	cmd := exec.Command("bash", "--noprofile", "--norc", "-eo", "pipefail", script)
	cmd.Stdout = &out
	require.NoError(t, cmd.Run())
	assert.Equal(t, strconv.Itoa(cmd.Process.Pid), strings.TrimSpace(out.String()))
}

func TestNewPlanEncryptor(t *testing.T) {
	t.Run("the key is removed from the environment", func(t *testing.T) {
		t.Setenv(app.PlanEncryptionKeyEnv, "key")
		e, err := newPlanEncryptor()
		require.NoError(t, err)
		assert.NotNil(t, e)
		_, ok := os.LookupEnv(app.PlanEncryptionKeyEnv)
		assert.False(t, ok, "Terraform must not inherit the key")
	})

	t.Run("plan files are not encrypted without the key", func(t *testing.T) {
		t.Setenv(app.PlanEncryptionKeyEnv, "")
		e, err := newPlanEncryptor()
		require.NoError(t, err)
		assert.Nil(t, e)
	})
}

func TestNewMasker(t *testing.T) {
	t.Run("masks the values given", func(t *testing.T) {
		t.Setenv("TF_VAR_db_password", "s3cr3t")
		t.Setenv(masksEnv, "env:TF_VAR_db_password; regexp:AKIA[0-9A-Z]{16}")
		t.Setenv(masksSeparatorEnv, ";")
		m, err := newMasker()
		require.NoError(t, err)
		assert.Equal(t, "password=*** key=***", m.Mask("password=s3cr3t key=AKIAABCDEFGHIJKLMNOP"))
	})

	t.Run("nil without masks", func(t *testing.T) {
		t.Setenv(masksEnv, "")
		m, err := newMasker()
		require.NoError(t, err)
		assert.Nil(t, m)
	})

	t.Run("invalid masks", func(t *testing.T) {
		t.Setenv(masksEnv, "TF_VAR_db_password")
		_, err := newMasker()
		require.Error(t, err)
	})
}

func TestParsePlanRetentionDays(t *testing.T) {
	t.Parallel()
	for in, expect := range map[string]int{"": 0, "0": 0, "7": 7, " 30 ": 30, "400": 400} {
		days, err := parsePlanRetentionDays(in)
		require.NoError(t, err, in)
		assert.Equal(t, expect, days, in)
	}
	for _, in := range []string{"-1", "seven", "7d", "1.5"} {
		_, err := parsePlanRetentionDays(in)
		require.Error(t, err, in)
	}
}
