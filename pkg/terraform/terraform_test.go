package terraform

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/localstack"
)

var localstackContainer *localstack.LocalStackContainer

func TestMain(m *testing.M) {
	ctx := context.Background()

	var err error
	localstackContainer, err = localstack.Run(ctx, "localstack/localstack:1.4.0")
	defer func() {
		if err := testcontainers.TerminateContainer(localstackContainer); err != nil {
			fmt.Printf("failed to terminate container: %s", err.Error())
		}
	}()
	if err != nil {
		fmt.Printf("failed to start container: %s", err.Error())
		return
	}

	code := m.Run()
	os.Exit(code)
}

func getEndpoint(ctx context.Context) (string, error) {
	mappedPort, err := localstackContainer.MappedPort(ctx, "4566/tcp")
	if err != nil {
		return "", err
	}
	provider, err := testcontainers.NewDockerProvider()
	if err != nil {
		return "", err
	}
	defer func() {
		_ = provider.Close()
	}()

	host, err := provider.DaemonHost(ctx)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("http://%s:%d", host, mappedPort.Num()), nil
}

func TestTerraform_CompareVersion(t *testing.T) {
	tests := []struct {
		name      string
		version   string
		expectErr error
	}{
		{
			name:      "success",
			version:   "1.8.1",
			expectErr: nil,
		},
		{
			name:      "mismatch version",
			version:   "1.11.0",
			expectErr: errTerraformMissmatchVersion,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			params := &Params{
				Version: "1.8.1",
				WorkDir: "./testdata",
			}
			tf := New(params)
			err := tf.Setup(ctx)
			require.NoError(t, err)
			defer tf.Cleanup(ctx)
			err = tf.CompareVersion(ctx, tt.version)
			assert.ErrorIs(t, err, tt.expectErr)
		})
	}
}

func TestTerraform_Setup_invalidVersion(t *testing.T) {
	err := New(&Params{Version: "~> 1.9", WorkDir: t.TempDir()}).Setup(context.Background())
	require.ErrorContains(t, err, "~> 1.9")
}

func TestTerraform_SwitchWorkspace(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	// A configured backend, unlike the default one, needs init before a workspace can be selected.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.tf"), []byte(`terraform {
  backend "local" {}
}

output "workspace" {
  value = terraform.workspace
}
`), 0o600))
	tf := New(&Params{Version: "1.8.1", WorkDir: dir})
	require.NoError(t, tf.Setup(ctx))
	defer tf.Cleanup(ctx)

	initLog := new(strings.Builder)
	_, err := tf.Init(ctx, &InitParams{}, WithStream(initLog))
	require.NoError(t, err)
	afterInit := initLog.String()

	// Created the first time and selected the second time.
	require.NoError(t, tf.SwitchWorkspace(ctx, "staging"))
	require.NoError(t, tf.SwitchWorkspace(ctx, "staging"))
	require.Equal(t, afterInit, initLog.String(), "SwitchWorkspace writes to the stream of Init")

	plan, err := tf.Plan(ctx, &PlanParams{})
	require.NoError(t, err)
	require.Contains(t, plan.ChangedResult, `+ workspace = "staging"`)
}

func TestTerraform_Plan_Apply(t *testing.T) {
	ctx := context.Background()

	endpoint, err := getEndpoint(ctx)
	require.NoError(t, err)

	params := &Params{
		Version: "1.8.1",
		WorkDir: "./testdata",
	}
	tf := New(params)
	err = tf.Setup(ctx)
	require.NoError(t, err)
	defer tf.Cleanup(ctx)

	init, err := tf.Init(ctx, &InitParams{
		BackendConfig: map[string]string{
			"path": "./plan.tfstate",
		},
	})
	require.NoError(t, err)
	require.False(t, init.HasError)

	plan, err := tf.Plan(ctx, &PlanParams{
		Out: "./test.tfplan",
		Vars: []string{
			"endpoint=" + endpoint,
		},
	})
	require.NoError(t, err)
	require.Equal(t, "Plan: 1 to add, 0 to change, 0 to destroy.", plan.Result)

	apply, err := tf.Apply(ctx, &ApplyParams{
		PlanFilePath: "./test.tfplan",
	})
	require.NoError(t, err)
	require.Equal(t, "Apply complete! Resources: 1 added, 0 changed, 0 destroyed.", apply.Result)
}

func TestTerraform_Plan_IsEmptyPlan(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	tf := New(&Params{Version: "1.8.1", WorkDir: dir})
	require.NoError(t, tf.Setup(ctx))
	defer tf.Cleanup(ctx)
	// terraform_data is a part of Terraform, so no provider is downloaded.
	plan := func(config string) *Output {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "main.tf"), []byte(config), 0o600))
		_, err := tf.Init(ctx, &InitParams{})
		require.NoError(t, err)
		out, err := tf.Plan(ctx, &PlanParams{Out: "test.tfplan"})
		require.NoError(t, err)
		return out
	}

	require.False(t, plan(`resource "terraform_data" "a" {}`).IsEmptyPlan)
	_, err := tf.Apply(ctx, &ApplyParams{PlanFilePath: "test.tfplan"})
	require.NoError(t, err)
	require.True(t, plan(`resource "terraform_data" "a" {}`).IsEmptyPlan)

	const output = `
output "a" {
  value = 1
}
`
	require.False(t, plan(`resource "terraform_data" "a" {}`+output).IsEmptyPlan)

	moved := plan(`resource "terraform_data" "b" {}

moved {
  from = terraform_data.a
  to   = terraform_data.b
}
`)
	require.True(t, moved.HasNoChanges)
	require.False(t, moved.IsEmptyPlan, "the move has to be applied")
}
