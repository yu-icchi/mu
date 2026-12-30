package app

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/yu-icchi/mu/pkg/command"
	"github.com/yu-icchi/mu/pkg/config"
	"github.com/yu-icchi/mu/pkg/encryption"
	"github.com/yu-icchi/mu/pkg/github"
	"github.com/yu-icchi/mu/pkg/terraform"
)

const (
	testActionURL = "https://github.com/test/mu/actions/runs/test-run-id"
	testPlanData  = "plan data"
)

// newTestEncryptor returns an encryptor with a low scrypt work factor, to keep tests fast.
func newTestEncryptor(t *testing.T, key string) *encryption.Encryptor {
	t.Helper()
	e, err := encryption.New(key, encryption.WithWorkFactor(10))
	require.NoError(t, err)
	return e
}

func encryptForTest(t *testing.T, e *encryption.Encryptor, plain string) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, e.Encrypt(&buf, strings.NewReader(plain)))
	return buf.Bytes()
}

func newTestEncryptionProject(dir string) *config.Project {
	return &config.Project{
		Name:      "test",
		Dir:       dir,
		Workspace: "default",
		Terraform: &config.Terraform{Version: "1.9.1"},
		Plan:      &config.Plan{Paths: []string{"*.tf*"}},
		Apply:     &config.Apply{RequireUndiverged: new(false)},
	}
}

func expectStatus(ctx context.Context, m *mock, mode string, status github.Status, desc string) {
	m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
		Sha:       "test-sha",
		Status:    status,
		TargetURL: testActionURL,
		Desc:      desc,
		Context:   "mu/" + mode + ": test",
	}).Return(nil)
}

func expectTerraformInit(ctx context.Context, m *mock) {
	m.terraform.EXPECT().Setup(ctx).Return(nil)
	m.terraform.EXPECT().CompareVersion(ctx, "1.9.1").Return(nil)
	m.terraform.EXPECT().SwitchWorkspace(ctx, "default").Return(nil)
	m.terraform.EXPECT().Init(ctx, gomock.Any(), gomock.Any()).Return(&terraform.Output{RawLog: "init log"}, nil)
}

func TestApp_tfPlan_encryption(t *testing.T) {
	t.Setenv("GITHUB_REPOSITORY", "test/mu")
	t.Setenv("GITHUB_RUN_ID", "test-run-id")

	// expectPlan expects a plan that writes the plan file into dir, as terraform plan -out does,
	// and returns ret.
	expectPlan := func(ctx context.Context, m *mock, dir string, ret *terraform.Output) {
		expectStatus(ctx, m, "plan", github.PendingStatus, "in progress...")
		m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(nil, github.ErrNotFound)
		m.github.EXPECT().CreateLabel(ctx, "mu_lock_test", "PR: #1", "").Return(nil)
		m.github.EXPECT().AddPullRequestLabels(ctx, 1, []string{"mu_lock_test"}).Return(nil)
		expectTerraformInit(ctx, m)
		m.terraform.EXPECT().Plan(ctx, gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, params *terraform.PlanParams, _ ...terraform.Option) (*terraform.Output, error) {
				if !ret.HasError {
					if err := os.WriteFile(filepath.Join(dir, params.Out), []byte(testPlanData), 0o600); err != nil {
						return nil, err
					}
				}
				return ret, nil
			})
		m.github.EXPECT().ListPullRequestComments(ctx, 1).Return([]*github.Comment{}, nil)
		m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Any()).Return(nil)
	}

	t.Run("only the encrypted plan file is left to upload", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		app, m := newTestAppAndMock(ctrl)
		app.planEncryptor = newTestEncryptor(t, "key")
		ctx := context.Background()
		dir := t.TempDir()
		expectPlan(ctx, m, dir, &terraform.Output{Result: "plan result", RawLog: "plan log"})
		expectStatus(ctx, m, "plan", github.SuccessStatus, "plan result")

		out, err := app.tfPlan(ctx, 1, "test-sha", newTestEncryptionProject(dir), &command.Plan{})
		require.NoError(t, err)

		encryptedPath := filepath.Join(dir, testPlanFilename+encryption.Ext)
		assert.Equal(t, &outputPlan{path: encryptedPath, result: "plan result"}, out)
		assert.NoFileExists(t, filepath.Join(dir, testPlanFilename))
		encrypted, err := os.ReadFile(encryptedPath)
		require.NoError(t, err)
		assert.NotContains(t, string(encrypted), testPlanData)
		var decrypted bytes.Buffer
		require.NoError(t, app.planEncryptor.Decrypt(&decrypted, bytes.NewReader(encrypted)))
		assert.Equal(t, testPlanData, decrypted.String())
	})

	t.Run("a failed plan, which writes no plan file, is not encrypted", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		app, m := newTestAppAndMock(ctrl)
		app.planEncryptor = newTestEncryptor(t, "key")
		ctx := context.Background()
		dir := t.TempDir()
		expectPlan(ctx, m, dir, &terraform.Output{HasError: true, RawLog: "plan error log"})
		expectStatus(ctx, m, "plan", github.FailureStatus, "failed.")

		_, err := app.tfPlan(ctx, 1, "test-sha", newTestEncryptionProject(dir), &command.Plan{})
		require.ErrorIs(t, err, errPlanFailed)
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		assert.Empty(t, entries)
	})
}

func TestApp_tfApply_encryption(t *testing.T) {
	t.Setenv("GITHUB_REPOSITORY", "test/mu")
	t.Setenv("GITHUB_RUN_ID", "test-run-id")
	key := newTestEncryptor(t, "key")
	anotherKey := newTestEncryptor(t, "another key")

	tests := []struct {
		name      string
		encryptor *encryption.Encryptor
		// files are the files in the downloaded artifact.
		files map[string][]byte
		// comment is a part of the comment that explains a refused plan file.
		comment   string
		expectErr error
	}{
		{
			name:      "the encrypted plan file is decrypted and applied",
			encryptor: key,
			files:     map[string][]byte{testPlanFilename + encryption.Ext: encryptForTest(t, key, testPlanData)},
		},
		{
			name:      "a plain plan file is refused while plan files are encrypted",
			encryptor: key,
			files:     map[string][]byte{testPlanFilename: []byte(testPlanData)},
			comment:   "is not encrypted, but `MU_PLAN_ENCRYPTION_KEY` is set",
			expectErr: errPlanFileNotEncrypted,
		},
		{
			name:      "an encrypted plan file is refused without the key",
			encryptor: nil,
			files:     map[string][]byte{testPlanFilename + encryption.Ext: encryptForTest(t, key, testPlanData)},
			comment:   "is encrypted, but `MU_PLAN_ENCRYPTION_KEY` is not set",
			expectErr: errPlanFileEncrypted,
		},
		{
			name:      "a plan file encrypted with another key is refused",
			encryptor: key,
			files:     map[string][]byte{testPlanFilename + encryption.Ext: encryptForTest(t, anotherKey, testPlanData)},
			comment:   "Could not decrypt the plan file for the `test` project",
			expectErr: encryption.ErrWrongKey,
		},
		{
			name:      "an encrypted plan file next to a forged plain one is decrypted over it",
			encryptor: key,
			files: map[string][]byte{
				testPlanFilename:                  []byte("forged plan"),
				testPlanFilename + encryption.Ext: encryptForTest(t, key, testPlanData),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			app, m := newTestAppAndMock(ctrl)
			app.planEncryptor = tt.encryptor
			ctx := context.Background()
			dir := t.TempDir()

			m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(&github.PullRequest{Number: 1}, nil)
			expectStatus(ctx, m, "apply", github.PendingStatus, "in progress...")
			m.github.EXPECT().DownloadArtifact(ctx, int64(1), gomock.Any()).
				DoAndReturn(func(_ context.Context, _ int64, w io.Writer) error {
					_, err := io.WriteString(w, "zip")
					return err
				})
			m.archive.EXPECT().Decompress(dir, filepath.Join(dir, testPlanFilename+".zip")).
				DoAndReturn(func(dest, _ string) error {
					for name, data := range tt.files {
						if err := os.WriteFile(filepath.Join(dest, name), data, 0o600); err != nil {
							return err
						}
					}
					return nil
				})
			if tt.expectErr == nil {
				expectTerraformInit(ctx, m)
				m.terraform.EXPECT().Apply(ctx, &terraform.ApplyParams{PlanFilePath: testPlanFilename}, gomock.Any()).
					DoAndReturn(func(context.Context, *terraform.ApplyParams, ...terraform.Option) (*terraform.Output, error) {
						plan, err := os.ReadFile(filepath.Join(dir, testPlanFilename))
						require.NoError(t, err)
						assert.Equal(t, testPlanData, string(plan))
						return &terraform.Output{Result: "apply result", RawLog: "apply log"}, nil
					})
				m.github.EXPECT().ListPullRequestComments(ctx, 1).Return([]*github.Comment{}, nil)
				m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Any()).Return(nil)
				expectStatus(ctx, m, "apply", github.SuccessStatus, "Apply succeeded.")
			} else {
				m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Any()).
					DoAndReturn(func(_ context.Context, _ int, body string) error {
						assert.True(t, strings.HasPrefix(body, muPlanMeta+"\n"), body)
						assert.Contains(t, body, tt.comment)
						return nil
					})
				expectStatus(ctx, m, "apply", github.FailureStatus, "failed.")
			}

			artifact := &github.Artifact{ID: 1, Name: "mu_test_default_1"}
			pr := &github.PullRequest{Number: 1, HeadSHA: "test-sha"}
			out, err := app.tfApply(ctx, pr, newTestEncryptionProject(dir), artifact, github.Reviews{})
			if tt.expectErr != nil {
				require.ErrorIs(t, err, tt.expectErr)
			} else {
				require.NoError(t, err)
				assert.Equal(t, &outputApply{result: "apply result"}, out)
			}
			// Neither the archive nor the plan file, encrypted or not, is left behind.
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			assert.Empty(t, entries)
		})
	}
}
