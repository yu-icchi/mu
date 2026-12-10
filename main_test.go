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
