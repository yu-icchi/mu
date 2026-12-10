package main

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yu-icchi/mu/pkg/app"
)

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
