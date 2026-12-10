package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/yu-icchi/mu/pkg/command"
	"github.com/yu-icchi/mu/pkg/github"
	"github.com/yu-icchi/mu/pkg/mask"
	"github.com/yu-icchi/mu/pkg/terraform"
	tfMock "github.com/yu-icchi/mu/pkg/terraform/mock"
)

const testSecret = "s3cr3t-p@ss"

func newTestMasker(t *testing.T) *mask.Masker {
	t.Helper()
	m, err := mask.Parse("env:TEST_SECRET,regexp:AKIA[0-9A-Z]{16}", "", func(name string) string {
		if name == "TEST_SECRET" {
			return testSecret
		}
		return ""
	})
	require.NoError(t, err)
	return m
}

// secretOutput returns Terraform output with the secret in every text field.
func secretOutput() *terraform.Output {
	return &terraform.Output{
		Result:             "Plan: 1 to add, 0 to change, 0 to destroy. " + testSecret,
		OutsideTerraform:   "outside " + testSecret,
		ChangedResult:      `+ password = "` + testSecret + `"` + "\n" + `+ access_key = "AKIAABCDEFGHIJKLMNOP"`,
		Warning:            "warning " + testSecret,
		Error:              errors.New("error " + testSecret),
		RawLog:             "raw " + testSecret,
		HasAddOrUpdateOnly: true,
	}
}

// writeToStream writes the secret to the stream that opts set, split over two writes.
func writeToStream(t *testing.T, opts []terraform.Option) {
	t.Helper()
	stream := terraform.StreamOf(opts...)
	require.NotNil(t, stream)
	half := len(testSecret) / 2
	_, err := io.WriteString(stream, "password = "+testSecret[:half])
	require.NoError(t, err)
	_, err = io.WriteString(stream, testSecret[half:]+"\nlast line "+testSecret)
	require.NoError(t, err)
}

func TestMaskedTerraform(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	newMasked := func(t *testing.T) (*maskedTerraform, *tfMock.MockTerraform) {
		t.Helper()
		m := tfMock.NewMockTerraform(gomock.NewController(t))
		return &maskedTerraform{tf: m, masker: newTestMasker(t)}, m
	}

	t.Run("plan output, stream and errors", func(t *testing.T) {
		t.Parallel()
		tf, m := newMasked(t)
		var stream bytes.Buffer
		opts := []terraform.Option{terraform.WithStream(&stream)}
		m.EXPECT().Plan(ctx, gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, _ *terraform.PlanParams, opts ...terraform.Option) (*terraform.Output, error) {
				writeToStream(t, opts)
				return secretOutput(), nil
			})

		out, err := tf.Plan(ctx, &terraform.PlanParams{}, opts...)
		require.NoError(t, err)
		assert.Equal(t, &terraform.Output{
			Result:             "Plan: 1 to add, 0 to change, 0 to destroy. ***",
			OutsideTerraform:   "outside ***",
			ChangedResult:      `+ password = "***"` + "\n" + `+ access_key = "***"`,
			Warning:            "warning ***",
			Error:              out.Error,
			RawLog:             "raw ***",
			HasAddOrUpdateOnly: true,
		}, out)
		require.EqualError(t, out.Error, "error ***")
		// The last line is written when the command finishes.
		assert.Equal(t, "password = ***\nlast line ***", stream.String())
		// The caller's options keep their stream.
		assert.Same(t, &stream, terraform.StreamOf(opts...))
	})

	t.Run("init and apply", func(t *testing.T) {
		t.Parallel()
		tf, m := newMasked(t)
		m.EXPECT().Init(ctx, gomock.Any()).Return(secretOutput(), nil)
		m.EXPECT().Apply(ctx, gomock.Any()).Return(secretOutput(), nil)

		out, err := tf.Init(ctx, &terraform.InitParams{})
		require.NoError(t, err)
		assert.Equal(t, "raw ***", out.RawLog)
		out, err = tf.Apply(ctx, &terraform.ApplyParams{})
		require.NoError(t, err)
		assert.Equal(t, "raw ***", out.RawLog)
	})

	t.Run("errors still wrap the original error", func(t *testing.T) {
		t.Parallel()
		tf, m := newMasked(t)
		base := errors.New("exit status 1")
		secretErr := errors.Join(errors.New("password "+testSecret), base)
		m.EXPECT().Setup(ctx).Return(secretErr)
		m.EXPECT().CompareVersion(ctx, "1.9.1").Return(secretErr)
		m.EXPECT().SwitchWorkspace(ctx, "dev").Return(secretErr)
		m.EXPECT().Version(ctx).Return("1.9.1", nil, secretErr)
		m.EXPECT().Plan(ctx, gomock.Any()).Return(nil, secretErr)

		_, _, versionErr := tf.Version(ctx)
		_, planErr := tf.Plan(ctx, &terraform.PlanParams{})
		for _, err := range []error{
			tf.Setup(ctx), tf.CompareVersion(ctx, "1.9.1"), tf.SwitchWorkspace(ctx, "dev"), versionErr, planErr,
		} {
			require.ErrorIs(t, err, base)
			assert.NotContains(t, err.Error(), testSecret)
			assert.Contains(t, err.Error(), "password ***")
		}
	})

	t.Run("force-unlock, import and state rm", func(t *testing.T) {
		t.Parallel()
		tf, m := newMasked(t)
		m.EXPECT().ForceUnlock(ctx, "lock-id").Return(&terraform.ForceUnlockOutput{
			Result: "unlocked " + testSecret, HasError: true, Error: errors.New("error " + testSecret),
		}, nil)
		m.EXPECT().Import(ctx, gomock.Any()).Return(&terraform.ImportOutput{
			Result: "imported " + testSecret, HasError: true, Error: errors.New("error " + testSecret),
		}, nil)
		m.EXPECT().StateRm(ctx, gomock.Any()).Return(&terraform.StateRmOutput{
			Result: "removed " + testSecret, HasError: true, Error: errors.New("error " + testSecret),
		}, nil)

		unlockOut, err := tf.ForceUnlock(ctx, "lock-id")
		require.NoError(t, err)
		assert.Equal(t, "unlocked ***", unlockOut.Result)
		require.EqualError(t, unlockOut.Error, "error ***")
		assert.True(t, unlockOut.HasError)

		importOut, err := tf.Import(ctx, &terraform.ImportParams{})
		require.NoError(t, err)
		assert.Equal(t, "imported ***", importOut.Result)
		require.EqualError(t, importOut.Error, "error ***")

		stateRmOut, err := tf.StateRm(ctx, &terraform.StateRmParams{})
		require.NoError(t, err)
		assert.Equal(t, "removed ***", stateRmOut.Result)
		require.EqualError(t, stateRmOut.Error, "error ***")
	})
}

func TestApp_tfPlan_masks(t *testing.T) {
	t.Setenv("GITHUB_REPOSITORY", "test/mu")
	t.Setenv("GITHUB_RUN_ID", "test-run-id")
	summaryPath := filepath.Join(t.TempDir(), "summary.md")
	t.Setenv("GITHUB_STEP_SUMMARY", summaryPath)

	ctrl := gomock.NewController(t)
	app, m := newTestAppAndMock(ctrl)
	app.masker = newTestMasker(t)
	ctx := context.Background()

	expectStatus(ctx, m, "plan", github.PendingStatus, "in progress...")
	m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(nil, github.ErrNotFound)
	m.github.EXPECT().CreateLabel(ctx, "mu_lock_test", "PR: #1", "").Return(nil)
	m.github.EXPECT().AddPullRequestLabels(ctx, 1, []string{"mu_lock_test"}).Return(nil)
	expectTerraformInit(ctx, m)
	m.terraform.EXPECT().Plan(ctx, gomock.Any(), gomock.Any()).Return(secretOutput(), nil)
	m.github.EXPECT().ListPullRequestComments(ctx, 1).Return([]*github.Comment{}, nil)
	var comments []string
	m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ int, body string) error {
			comments = append(comments, body)
			return nil
		}).MinTimes(1)
	expectStatus(ctx, m, "plan", github.SuccessStatus, "Plan: 1 to add, 0 to change, 0 to destroy. ***")

	out, err := app.tfPlan(ctx, 1, "test-sha", newTestEncryptionProject(t.TempDir()), &command.Plan{})
	require.NoError(t, err)

	// The result also becomes the projects action output.
	assert.Equal(t, "Plan: 1 to add, 0 to change, 0 to destroy. ***", out.result)
	comment := strings.Join(comments, "\n")
	assert.Contains(t, comment, `password = "***"`)
	assert.NotContains(t, comment, testSecret)
	assert.NotContains(t, comment, "AKIAABCDEFGHIJKLMNOP")
	summary, err := os.ReadFile(summaryPath)
	require.NoError(t, err)
	assert.Contains(t, string(summary), "raw ***")
	assert.NotContains(t, string(summary), testSecret)
}
