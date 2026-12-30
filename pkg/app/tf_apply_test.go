package app

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/yu-icchi/mu/pkg/command"
	"github.com/yu-icchi/mu/pkg/config"
	"github.com/yu-icchi/mu/pkg/github"
	"github.com/yu-icchi/mu/pkg/terraform"
)

const testPlanFilename = "test_default_1.tfplan"

// fakeDecompress stands in for archive.Decompress: it checks that the plan archive was
// downloaded and writes the plan file into dest as the real archiver would, then returns err.
func fakeDecompress(t *testing.T, err error) func(dest, src string) error {
	t.Helper()
	return func(dest, src string) error {
		assert.FileExists(t, src)
		if werr := os.WriteFile(filepath.Join(dest, testPlanFilename), []byte("plan data"), 0o600); werr != nil {
			return werr
		}
		return err
	}
}

func TestApp_tfApply(t *testing.T) {
	t.Setenv("GITHUB_REPOSITORY", "test/mu")
	t.Setenv("GITHUB_RUN_ID", "test-run-id")
	// Dir is set per subtest to its own temporary directory, because apply downloads and
	// extracts the plan file there.
	project := &config.Project{
		Name:      "test",
		Workspace: "default",
		Terraform: &config.Terraform{
			Version: "1.9.1",
		},
		Plan: &config.Plan{
			Paths: []string{"*.tf*"},
			Auto:  true,
		},
		Apply: &config.Apply{
			RequireApprovals: 0,
		},
	}
	projectRequiringApprovals := *project
	projectRequiringApprovals.Apply = &config.Apply{
		RequireApprovals: 2,
	}
	type args struct {
		ctx      context.Context
		prNum    int
		sha      string
		cfg      *config.Project
		artifact *github.Artifact
		reviews  github.Reviews
	}
	tests := []struct {
		name      string
		args      args
		prepare   func(ctx context.Context, m *mock, t *testing.T, dir string)
		expect    *outputApply
		expectErr error
	}{
		{
			name: "success",
			args: args{
				ctx:   context.Background(),
				prNum: 1,
				sha:   "test-sha",
				cfg:   project,
				artifact: &github.Artifact{
					ID:   1,
					Name: "mu_test",
				},
				reviews: github.Reviews{},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T, dir string) {
				actionURL := "https://github.com/test/mu/actions/runs/test-run-id"
				src := "mu/apply: test"
				m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(&github.PullRequest{
					ID:             1,
					Number:         1,
					Title:          "title",
					CreatedAt:      time.Time{},
					HeadSHA:        "",
					MergeableState: "clean",
					Labels:         nil,
				}, nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.PendingStatus,
					TargetURL: actionURL,
					Desc:      "in progress...",
					Context:   src,
				}).Return(nil)
				m.github.EXPECT().DownloadArtifact(ctx, int64(1), gomock.Any()).
					DoAndReturn(func(ctx context.Context, artifactID int64, file io.Writer) error {
						_, err := io.Copy(file, strings.NewReader("plan data"))
						return err
					})
				m.archive.EXPECT().Decompress(dir, filepath.Join(dir, testPlanFilename+".zip")).DoAndReturn(fakeDecompress(t, nil))
				m.terraform.EXPECT().Setup(ctx).Return(nil)
				m.terraform.EXPECT().CompareVersion(ctx, "1.9.1").Return(nil)
				m.terraform.EXPECT().SwitchWorkspace(ctx, "default").Return(nil)
				m.terraform.EXPECT().Init(ctx, gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, params *terraform.InitParams, opts ...terraform.Option) (*terraform.Output, error) {
						expectParams := &terraform.InitParams{
							BackendConfig:     nil,
							BackendConfigPath: "",
						}
						assert.Equal(t, expectParams, params)
						assert.Len(t, opts, 1)
						return &terraform.Output{
							RawLog: "init log",
						}, nil
					})
				m.terraform.EXPECT().Apply(ctx, gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, params *terraform.ApplyParams, opts ...terraform.Option) (*terraform.Output, error) {
						expectParams := &terraform.ApplyParams{
							PlanFilePath: "test_default_1.tfplan",
						}
						assert.Equal(t, expectParams, params)
						return &terraform.Output{
							Result:             "apply result",
							OutsideTerraform:   "",
							ChangedResult:      "",
							Warning:            "",
							HasAddOrUpdateOnly: false,
							HasDestroy:         false,
							HasNoChanges:       false,
							HasError:           false,
							HasParseError:      false,
							Error:              nil,
							RawLog:             "apply log",
						}, nil
					})
				m.github.EXPECT().ListPullRequestComments(ctx, 1).Return([]*github.Comment{}, nil)
				m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Any()).Return(nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.SuccessStatus,
					TargetURL: actionURL,
					Desc:      "Apply succeeded.",
					Context:   src,
				}).Return(nil)
			},
			expect: &outputApply{
				result: "apply result",
			},
			expectErr: nil,
		},
		{
			name: "failed terraform init",
			args: args{
				ctx:   context.Background(),
				prNum: 1,
				sha:   "test-sha",
				cfg:   project,
				artifact: &github.Artifact{
					ID:   1,
					Name: "mu_test",
				},
				reviews: github.Reviews{},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T, dir string) {
				actionURL := "https://github.com/test/mu/actions/runs/test-run-id"
				src := "mu/apply: test"
				m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(&github.PullRequest{
					ID:             1,
					Number:         1,
					Title:          "title",
					CreatedAt:      time.Time{},
					HeadSHA:        "",
					MergeableState: "clean",
					Labels:         nil,
				}, nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.PendingStatus,
					TargetURL: actionURL,
					Desc:      "in progress...",
					Context:   src,
				}).Return(nil)
				m.github.EXPECT().DownloadArtifact(ctx, int64(1), gomock.Any()).
					DoAndReturn(func(ctx context.Context, artifactID int64, file io.Writer) error {
						_, err := io.Copy(file, strings.NewReader("plan data"))
						return err
					})
				m.archive.EXPECT().Decompress(dir, filepath.Join(dir, testPlanFilename+".zip")).DoAndReturn(fakeDecompress(t, nil))
				m.terraform.EXPECT().Setup(ctx).Return(nil)
				m.terraform.EXPECT().CompareVersion(ctx, "1.9.1").Return(nil)
				m.terraform.EXPECT().Init(ctx, gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, params *terraform.InitParams, opts ...terraform.Option) (*terraform.Output, error) {
						expectParams := &terraform.InitParams{
							BackendConfig:     nil,
							BackendConfigPath: "",
						}
						assert.Equal(t, expectParams, params)
						assert.Len(t, opts, 1)
						return &terraform.Output{
							RawLog:   "init error log",
							HasError: true,
						}, nil
					})
				m.github.EXPECT().ListPullRequestComments(ctx, 1).Return([]*github.Comment{}, nil)
				m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Any()).Return(nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.FailureStatus,
					TargetURL: actionURL,
					Desc:      "failed.",
					Context:   src,
				}).Return(nil)
			},
			expectErr: errInitFailed,
		},
		{
			name: "failed terraform apply",
			args: args{
				ctx:   context.Background(),
				prNum: 1,
				sha:   "test-sha",
				cfg:   project,
				artifact: &github.Artifact{
					ID:   1,
					Name: "mu_test",
				},
				reviews: github.Reviews{},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T, dir string) {
				actionURL := "https://github.com/test/mu/actions/runs/test-run-id"
				src := "mu/apply: test"
				m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(&github.PullRequest{
					ID:             1,
					Number:         1,
					Title:          "title",
					CreatedAt:      time.Time{},
					HeadSHA:        "",
					MergeableState: "clean",
					Labels:         nil,
				}, nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.PendingStatus,
					TargetURL: actionURL,
					Desc:      "in progress...",
					Context:   src,
				}).Return(nil)
				m.github.EXPECT().DownloadArtifact(ctx, int64(1), gomock.Any()).
					DoAndReturn(func(ctx context.Context, artifactID int64, file io.Writer) error {
						_, err := io.Copy(file, strings.NewReader("plan data"))
						return err
					})
				m.archive.EXPECT().Decompress(dir, filepath.Join(dir, testPlanFilename+".zip")).DoAndReturn(fakeDecompress(t, nil))
				m.terraform.EXPECT().Setup(ctx).Return(nil)
				m.terraform.EXPECT().CompareVersion(ctx, "1.9.1").Return(nil)
				m.terraform.EXPECT().SwitchWorkspace(ctx, "default").Return(nil)
				m.terraform.EXPECT().Init(ctx, gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, params *terraform.InitParams, opts ...terraform.Option) (*terraform.Output, error) {
						expectParams := &terraform.InitParams{
							BackendConfig:     nil,
							BackendConfigPath: "",
						}
						assert.Equal(t, expectParams, params)
						assert.Len(t, opts, 1)
						return &terraform.Output{
							RawLog: "init log",
						}, nil
					})
				m.terraform.EXPECT().Apply(ctx, gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, params *terraform.ApplyParams, opts ...terraform.Option) (*terraform.Output, error) {
						expectParams := &terraform.ApplyParams{
							PlanFilePath: "test_default_1.tfplan",
						}
						assert.Equal(t, expectParams, params)
						return &terraform.Output{
							Result:             "apply error result",
							OutsideTerraform:   "",
							ChangedResult:      "",
							Warning:            "",
							HasAddOrUpdateOnly: false,
							HasDestroy:         false,
							HasNoChanges:       false,
							HasError:           true,
							HasParseError:      false,
							Error:              nil,
							RawLog:             "apply error log",
						}, nil
					})
				m.github.EXPECT().ListPullRequestComments(ctx, 1).Return([]*github.Comment{}, nil)
				m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Any()).Return(nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.FailureStatus,
					TargetURL: actionURL,
					Desc:      "failed.",
					Context:   src,
				}).Return(nil)
			},
			expectErr: errApplyFailed,
		},
		{
			name: "failed to lock: github.FindPullRequestByLabel",
			args: args{
				ctx:   context.Background(),
				prNum: 1,
				sha:   "test-sha",
				cfg:   project,
				artifact: &github.Artifact{
					ID:   1,
					Name: "mu_test",
				},
				reviews: github.Reviews{},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T, dir string) {
				actionURL := "https://github.com/test/mu/actions/runs/test-run-id"
				src := "mu/apply: test"
				m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(nil, assert.AnError)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.FailureStatus,
					TargetURL: actionURL,
					Desc:      "failed.",
					Context:   src,
				}).Return(nil)
			},
			expectErr: assert.AnError,
		},
		{
			name: "failed to update pending status",
			args: args{
				ctx:   context.Background(),
				prNum: 1,
				sha:   "test-sha",
				cfg:   project,
				artifact: &github.Artifact{
					ID:   1,
					Name: "mu_test",
				},
				reviews: github.Reviews{},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T, dir string) {
				actionURL := "https://github.com/test/mu/actions/runs/test-run-id"
				src := "mu/apply: test"
				m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(&github.PullRequest{
					ID:             1,
					Number:         1,
					Title:          "title",
					CreatedAt:      time.Time{},
					HeadSHA:        "",
					MergeableState: "clean",
					Labels:         nil,
				}, nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.PendingStatus,
					TargetURL: actionURL,
					Desc:      "in progress...",
					Context:   src,
				}).Return(assert.AnError)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.FailureStatus,
					TargetURL: actionURL,
					Desc:      "failed.",
					Context:   src,
				}).Return(nil)
			},
			expectErr: assert.AnError,
		},
		{
			name: "failed to download plan file",
			args: args{
				ctx:   context.Background(),
				prNum: 1,
				sha:   "test-sha",
				cfg:   project,
				artifact: &github.Artifact{
					ID:   1,
					Name: "mu_test",
				},
				reviews: github.Reviews{},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T, dir string) {
				actionURL := "https://github.com/test/mu/actions/runs/test-run-id"
				src := "mu/apply: test"
				m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(&github.PullRequest{
					ID:             1,
					Number:         1,
					Title:          "title",
					CreatedAt:      time.Time{},
					HeadSHA:        "",
					MergeableState: "clean",
					Labels:         nil,
				}, nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.PendingStatus,
					TargetURL: actionURL,
					Desc:      "in progress...",
					Context:   src,
				}).Return(nil)
				m.github.EXPECT().DownloadArtifact(ctx, int64(1), gomock.Any()).
					DoAndReturn(func(ctx context.Context, artifactID int64, file io.Writer) error {
						_, err := io.Copy(file, strings.NewReader("plan data"))
						assert.NoError(t, err)
						return assert.AnError
					})
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.FailureStatus,
					TargetURL: actionURL,
					Desc:      "failed.",
					Context:   src,
				}).Return(nil)
			},
			expectErr: assert.AnError,
		},
		{
			name: "failed to decompress archive file",
			args: args{
				ctx:   context.Background(),
				prNum: 1,
				sha:   "test-sha",
				cfg:   project,
				artifact: &github.Artifact{
					ID:   1,
					Name: "mu_test",
				},
				reviews: github.Reviews{},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T, dir string) {
				actionURL := "https://github.com/test/mu/actions/runs/test-run-id"
				src := "mu/apply: test"
				m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(&github.PullRequest{
					ID:             1,
					Number:         1,
					Title:          "title",
					CreatedAt:      time.Time{},
					HeadSHA:        "",
					MergeableState: "clean",
					Labels:         nil,
				}, nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.PendingStatus,
					TargetURL: actionURL,
					Desc:      "in progress...",
					Context:   src,
				}).Return(nil)
				m.github.EXPECT().DownloadArtifact(ctx, int64(1), gomock.Any()).
					DoAndReturn(func(ctx context.Context, artifactID int64, file io.Writer) error {
						_, err := io.Copy(file, strings.NewReader("plan data"))
						return err
					})
				m.archive.EXPECT().Decompress(dir, filepath.Join(dir, testPlanFilename+".zip")).DoAndReturn(fakeDecompress(t, assert.AnError))
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.FailureStatus,
					TargetURL: actionURL,
					Desc:      "failed.",
					Context:   src,
				}).Return(nil)
			},
			expectErr: assert.AnError,
		},
		{
			name: "failed to terraform setup",
			args: args{
				ctx:   context.Background(),
				prNum: 1,
				sha:   "test-sha",
				cfg:   project,
				artifact: &github.Artifact{
					ID:   1,
					Name: "mu_test",
				},
				reviews: github.Reviews{},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T, dir string) {
				actionURL := "https://github.com/test/mu/actions/runs/test-run-id"
				src := "mu/apply: test"
				m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(&github.PullRequest{
					ID:             1,
					Number:         1,
					Title:          "title",
					CreatedAt:      time.Time{},
					HeadSHA:        "",
					MergeableState: "clean",
					Labels:         nil,
				}, nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.PendingStatus,
					TargetURL: actionURL,
					Desc:      "in progress...",
					Context:   src,
				}).Return(nil)
				m.github.EXPECT().DownloadArtifact(ctx, int64(1), gomock.Any()).
					DoAndReturn(func(ctx context.Context, artifactID int64, file io.Writer) error {
						_, err := io.Copy(file, strings.NewReader("plan data"))
						return err
					})
				m.archive.EXPECT().Decompress(dir, filepath.Join(dir, testPlanFilename+".zip")).DoAndReturn(fakeDecompress(t, nil))
				m.terraform.EXPECT().Setup(ctx).Return(assert.AnError)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.FailureStatus,
					TargetURL: actionURL,
					Desc:      "failed.",
					Context:   src,
				}).Return(nil)
			},
			expectErr: assert.AnError,
		},
		{
			name: "failed to terraform compare version",
			args: args{
				ctx:   context.Background(),
				prNum: 1,
				sha:   "test-sha",
				cfg:   project,
				artifact: &github.Artifact{
					ID:   1,
					Name: "mu_test",
				},
				reviews: github.Reviews{},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T, dir string) {
				actionURL := "https://github.com/test/mu/actions/runs/test-run-id"
				src := "mu/apply: test"
				m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(&github.PullRequest{
					ID:             1,
					Number:         1,
					Title:          "title",
					CreatedAt:      time.Time{},
					HeadSHA:        "",
					MergeableState: "clean",
					Labels:         nil,
				}, nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.PendingStatus,
					TargetURL: actionURL,
					Desc:      "in progress...",
					Context:   src,
				}).Return(nil)
				m.github.EXPECT().DownloadArtifact(ctx, int64(1), gomock.Any()).
					DoAndReturn(func(ctx context.Context, artifactID int64, file io.Writer) error {
						_, err := io.Copy(file, strings.NewReader("plan data"))
						return err
					})
				m.archive.EXPECT().Decompress(dir, filepath.Join(dir, testPlanFilename+".zip")).DoAndReturn(fakeDecompress(t, nil))
				m.terraform.EXPECT().Setup(ctx).Return(nil)
				m.terraform.EXPECT().CompareVersion(ctx, "1.9.1").Return(assert.AnError)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.FailureStatus,
					TargetURL: actionURL,
					Desc:      "failed.",
					Context:   src,
				}).Return(nil)
			},
			expectErr: assert.AnError,
		},
		{
			name: "failed to terraform switch workspace",
			args: args{
				ctx:   context.Background(),
				prNum: 1,
				sha:   "test-sha",
				cfg:   project,
				artifact: &github.Artifact{
					ID:   1,
					Name: "mu_test",
				},
				reviews: github.Reviews{},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T, dir string) {
				actionURL := "https://github.com/test/mu/actions/runs/test-run-id"
				src := "mu/apply: test"
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.PendingStatus,
					TargetURL: actionURL,
					Desc:      "in progress...",
					Context:   src,
				}).Return(nil)
				m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(&github.PullRequest{
					ID:             1,
					Number:         1,
					Title:          "title",
					CreatedAt:      time.Time{},
					HeadSHA:        "",
					MergeableState: "clean",
					Labels:         nil,
				}, nil)
				m.github.EXPECT().DownloadArtifact(ctx, int64(1), gomock.Any()).
					DoAndReturn(func(ctx context.Context, artifactID int64, file io.Writer) error {
						_, err := io.Copy(file, strings.NewReader("plan data"))
						return err
					})
				m.archive.EXPECT().Decompress(dir, filepath.Join(dir, testPlanFilename+".zip")).DoAndReturn(fakeDecompress(t, nil))
				m.terraform.EXPECT().Setup(ctx).Return(nil)
				m.terraform.EXPECT().CompareVersion(ctx, "1.9.1").Return(nil)
				m.terraform.EXPECT().Init(ctx, gomock.Any(), gomock.Any()).Return(&terraform.Output{RawLog: "init log"}, nil)
				m.terraform.EXPECT().SwitchWorkspace(ctx, "default").Return(assert.AnError)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.FailureStatus,
					TargetURL: actionURL,
					Desc:      "failed.",
					Context:   src,
				}).Return(nil)
			},
			expectErr: assert.AnError,
		},
		{
			name: "failed to terraform init",
			args: args{
				ctx:   context.Background(),
				prNum: 1,
				sha:   "test-sha",
				cfg:   project,
				artifact: &github.Artifact{
					ID:   1,
					Name: "mu_test",
				},
				reviews: github.Reviews{},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T, dir string) {
				actionURL := "https://github.com/test/mu/actions/runs/test-run-id"
				src := "mu/apply: test"
				m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(&github.PullRequest{
					ID:             1,
					Number:         1,
					Title:          "title",
					CreatedAt:      time.Time{},
					HeadSHA:        "",
					MergeableState: "clean",
					Labels:         nil,
				}, nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.PendingStatus,
					TargetURL: actionURL,
					Desc:      "in progress...",
					Context:   src,
				}).Return(nil)
				m.github.EXPECT().DownloadArtifact(ctx, int64(1), gomock.Any()).
					DoAndReturn(func(ctx context.Context, artifactID int64, file io.Writer) error {
						_, err := io.Copy(file, strings.NewReader("plan data"))
						return err
					})
				m.archive.EXPECT().Decompress(dir, filepath.Join(dir, testPlanFilename+".zip")).DoAndReturn(fakeDecompress(t, nil))
				m.terraform.EXPECT().Setup(ctx).Return(nil)
				m.terraform.EXPECT().CompareVersion(ctx, "1.9.1").Return(nil)
				m.terraform.EXPECT().Init(ctx, gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, params *terraform.InitParams, opts ...terraform.Option) (*terraform.Output, error) {
						expectParams := &terraform.InitParams{
							BackendConfig:     nil,
							BackendConfigPath: "",
						}
						assert.Equal(t, expectParams, params)
						assert.Len(t, opts, 1)
						return nil, assert.AnError
					})
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.FailureStatus,
					TargetURL: actionURL,
					Desc:      "failed.",
					Context:   src,
				}).Return(nil)
			},
			expectErr: assert.AnError,
		},
		{
			name: "failed to terraform apply",
			args: args{
				ctx:   context.Background(),
				prNum: 1,
				sha:   "test-sha",
				cfg:   project,
				artifact: &github.Artifact{
					ID:   1,
					Name: "mu_test",
				},
				reviews: github.Reviews{},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T, dir string) {
				actionURL := "https://github.com/test/mu/actions/runs/test-run-id"
				src := "mu/apply: test"
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.PendingStatus,
					TargetURL: actionURL,
					Desc:      "in progress...",
					Context:   src,
				}).Return(nil)
				m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(&github.PullRequest{
					ID:             1,
					Number:         1,
					Title:          "title",
					CreatedAt:      time.Time{},
					HeadSHA:        "",
					MergeableState: "clean",
					Labels:         nil,
				}, nil)
				m.github.EXPECT().DownloadArtifact(ctx, int64(1), gomock.Any()).
					DoAndReturn(func(ctx context.Context, artifactID int64, file io.Writer) error {
						_, err := io.Copy(file, strings.NewReader("plan data"))
						return err
					})
				m.archive.EXPECT().Decompress(dir, filepath.Join(dir, testPlanFilename+".zip")).DoAndReturn(fakeDecompress(t, nil))
				m.terraform.EXPECT().Setup(ctx).Return(nil)
				m.terraform.EXPECT().CompareVersion(ctx, "1.9.1").Return(nil)
				m.terraform.EXPECT().SwitchWorkspace(ctx, "default").Return(nil)
				m.terraform.EXPECT().Init(ctx, gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, params *terraform.InitParams, opts ...terraform.Option) (*terraform.Output, error) {
						expectParams := &terraform.InitParams{
							BackendConfig:     nil,
							BackendConfigPath: "",
						}
						assert.Equal(t, expectParams, params)
						assert.Len(t, opts, 1)
						return &terraform.Output{
							RawLog: "init log",
						}, nil
					})
				m.terraform.EXPECT().Apply(ctx, gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, params *terraform.ApplyParams, opts ...terraform.Option) (*terraform.Output, error) {
						expectParams := &terraform.ApplyParams{
							PlanFilePath: "test_default_1.tfplan",
						}
						assert.Equal(t, expectParams, params)
						return nil, assert.AnError
					})
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.FailureStatus,
					TargetURL: actionURL,
					Desc:      "failed.",
					Context:   src,
				}).Return(nil)
			},
			expectErr: assert.AnError,
		},
		{
			name: "not found plan file",
			args: args{
				ctx:      context.Background(),
				prNum:    1,
				sha:      "test-sha",
				cfg:      project,
				artifact: nil,
				reviews:  github.Reviews{},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T, dir string) {
				actionURL := "https://github.com/test/mu/actions/runs/test-run-id"
				src := "mu/apply: test"
				m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(&github.PullRequest{
					ID:             1,
					Number:         1,
					Title:          "title",
					CreatedAt:      time.Time{},
					HeadSHA:        "",
					MergeableState: "clean",
					Labels:         nil,
				}, nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.PendingStatus,
					TargetURL: actionURL,
					Desc:      "in progress...",
					Context:   src,
				}).Return(nil)
				m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Any()).Return(nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.FailureStatus,
					TargetURL: actionURL,
					Desc:      "failed.",
					Context:   src,
				}).Return(nil)
			},
			expectErr: errNotFoundPlanFile,
		},
		{
			name: "not enough approvals",
			args: args{
				ctx:   context.Background(),
				prNum: 1,
				sha:   "test-sha",
				cfg:   &projectRequiringApprovals,
				artifact: &github.Artifact{
					ID:   1,
					Name: "mu_test",
				},
				// alice approved twice and bob withdrew his approval: one approval in total.
				reviews: github.Reviews{
					{UserLogin: "alice", State: "APPROVED", CanPush: true, CommitSHA: "test-sha"},
					{UserLogin: "bob", State: "APPROVED", CanPush: true, CommitSHA: "test-sha"},
					{UserLogin: "alice", State: "APPROVED", CanPush: true, CommitSHA: "test-sha"},
					{UserLogin: "bob", State: "CHANGES_REQUESTED", CanPush: true, CommitSHA: "test-sha"},
				},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T, dir string) {
				m.github.EXPECT().CreateIssueComment(ctx, 1,
					":x: At least 2 approvals are required before running `mu apply`. "+
						"Only approvals of the latest commit (test-sha) by people with write access to the repository count. "+
						"The number comes from the configuration file on the default branch.").Return(nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.FailureStatus,
					TargetURL: "https://github.com/test/mu/actions/runs/test-run-id",
					Desc:      "failed.",
					Context:   "mu/apply: test",
				}).Return(nil)
			},
			expectErr: errApprovalsRequired,
		},
		{
			name: "approvals by people without write access or of an earlier commit do not count",
			args: args{
				ctx:   context.Background(),
				prNum: 1,
				sha:   "test-sha",
				cfg:   &projectRequiringApprovals,
				artifact: &github.Artifact{
					ID:   1,
					Name: "mu_test",
				},
				reviews: github.Reviews{
					// Anyone can approve a pull request in a public repository.
					{UserLogin: "stranger1", State: "APPROVED", CanPush: false, CommitSHA: "test-sha"},
					{UserLogin: "stranger2", State: "APPROVED", CanPush: false, CommitSHA: "test-sha"},
					// alice approved before the latest commit was pushed.
					{UserLogin: "alice", State: "APPROVED", CanPush: true, CommitSHA: "old-sha"},
					{UserLogin: "bob", State: "APPROVED", CanPush: true, CommitSHA: "test-sha"},
				},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T, dir string) {
				m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Any()).Return(nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.FailureStatus,
					TargetURL: "https://github.com/test/mu/actions/runs/test-run-id",
					Desc:      "failed.",
					Context:   "mu/apply: test",
				}).Return(nil)
			},
			expectErr: errApprovalsRequired,
		},
		{
			// The approval check passes, so apply goes on to lock the project and look for the plan file.
			name: "enough approvals",
			args: args{
				ctx:      context.Background(),
				prNum:    1,
				sha:      "test-sha",
				cfg:      &projectRequiringApprovals,
				artifact: nil,
				reviews: github.Reviews{
					{UserLogin: "alice", State: "APPROVED", CanPush: true, CommitSHA: "test-sha"},
					{UserLogin: "bob", State: "COMMENTED", CanPush: true, CommitSHA: "test-sha"},
					{UserLogin: "bob", State: "APPROVED", CanPush: true, CommitSHA: "test-sha"},
				},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T, dir string) {
				actionURL := "https://github.com/test/mu/actions/runs/test-run-id"
				src := "mu/apply: test"
				m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(&github.PullRequest{
					ID:             1,
					Number:         1,
					MergeableState: "clean",
				}, nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.PendingStatus,
					TargetURL: actionURL,
					Desc:      "in progress...",
					Context:   src,
				}).Return(nil)
				m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Any()).Return(nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.FailureStatus,
					TargetURL: actionURL,
					Desc:      "failed.",
					Context:   src,
				}).Return(nil)
			},
			expectErr: errNotFoundPlanFile,
		},
		{
			name: "failed to github.CreateIssueComment",
			args: args{
				ctx:      context.Background(),
				prNum:    1,
				sha:      "test-sha",
				cfg:      project,
				artifact: nil,
				reviews:  github.Reviews{},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T, dir string) {
				actionURL := "https://github.com/test/mu/actions/runs/test-run-id"
				src := "mu/apply: test"
				m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(&github.PullRequest{
					ID:             1,
					Number:         1,
					Title:          "title",
					CreatedAt:      time.Time{},
					HeadSHA:        "",
					MergeableState: "clean",
					Labels:         nil,
				}, nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.PendingStatus,
					TargetURL: actionURL,
					Desc:      "in progress...",
					Context:   src,
				}).Return(nil)
				m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Any()).Return(assert.AnError)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.FailureStatus,
					TargetURL: actionURL,
					Desc:      "failed.",
					Context:   src,
				}).Return(nil)
			},
			expectErr: assert.AnError,
		},
		{
			name: "failed to update success status",
			args: args{
				ctx:   context.Background(),
				prNum: 1,
				sha:   "test-sha",
				cfg:   project,
				artifact: &github.Artifact{
					ID:   1,
					Name: "mu_test",
				},
				reviews: github.Reviews{},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T, dir string) {
				actionURL := "https://github.com/test/mu/actions/runs/test-run-id"
				src := "mu/apply: test"
				m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_test").Return(&github.PullRequest{
					ID:             1,
					Number:         1,
					Title:          "title",
					CreatedAt:      time.Time{},
					HeadSHA:        "",
					MergeableState: "clean",
					Labels:         nil,
				}, nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.PendingStatus,
					TargetURL: actionURL,
					Desc:      "in progress...",
					Context:   src,
				}).Return(nil)
				m.github.EXPECT().DownloadArtifact(ctx, int64(1), gomock.Any()).
					DoAndReturn(func(ctx context.Context, artifactID int64, file io.Writer) error {
						_, err := io.Copy(file, strings.NewReader("plan data"))
						return err
					})
				m.archive.EXPECT().Decompress(dir, filepath.Join(dir, testPlanFilename+".zip")).DoAndReturn(fakeDecompress(t, nil))
				m.terraform.EXPECT().Setup(ctx).Return(nil)
				m.terraform.EXPECT().CompareVersion(ctx, "1.9.1").Return(nil)
				m.terraform.EXPECT().SwitchWorkspace(ctx, "default").Return(nil)
				m.terraform.EXPECT().Init(ctx, gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, params *terraform.InitParams, opts ...terraform.Option) (*terraform.Output, error) {
						expectParams := &terraform.InitParams{
							BackendConfig:     nil,
							BackendConfigPath: "",
						}
						assert.Equal(t, expectParams, params)
						assert.Len(t, opts, 1)
						return &terraform.Output{
							RawLog: "init log",
						}, nil
					})
				m.terraform.EXPECT().Apply(ctx, gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, params *terraform.ApplyParams, opts ...terraform.Option) (*terraform.Output, error) {
						expectParams := &terraform.ApplyParams{
							PlanFilePath: "test_default_1.tfplan",
						}
						assert.Equal(t, expectParams, params)
						return &terraform.Output{
							Result:             "apply result",
							OutsideTerraform:   "",
							ChangedResult:      "",
							Warning:            "",
							HasAddOrUpdateOnly: false,
							HasDestroy:         false,
							HasNoChanges:       false,
							HasError:           false,
							HasParseError:      false,
							Error:              nil,
							RawLog:             "apply log",
						}, nil
					})
				m.github.EXPECT().ListPullRequestComments(ctx, 1).Return([]*github.Comment{}, nil)
				m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Any()).Return(nil)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.SuccessStatus,
					TargetURL: actionURL,
					Desc:      "Apply succeeded.",
					Context:   src,
				}).Return(assert.AnError)
				m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
					Sha:       "test-sha",
					Status:    github.FailureStatus,
					TargetURL: actionURL,
					Desc:      "failed.",
					Context:   src,
				}).Return(nil)
			},
			expectErr: assert.AnError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			app, mock := newTestAppAndMock(ctrl)
			dir := t.TempDir()
			cfg := *tt.args.cfg
			cfg.Dir = dir
			tt.prepare(tt.args.ctx, mock, t, dir)
			out, err := app.tfApply(tt.args.ctx, tt.args.prNum, tt.args.sha, &cfg, tt.args.artifact, tt.args.reviews)

			// Whatever the outcome, neither the downloaded archive nor the extracted plan file may remain.
			entries, readErr := os.ReadDir(dir)
			require.NoError(t, readErr)
			assert.Empty(t, entries)

			if tt.expectErr != nil {
				require.Error(t, err)
				assert.ErrorIs(t, err, tt.expectErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.expect, out)
		})
	}
}

// TestApp_executeTerraformApply_targets checks which projects mu apply goes on to apply.
// Every case stops at the missing plan file of the project it applies, or before applying anything.
func TestApp_executeTerraformApply_targets(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{
		Projects: []*config.Project{
			{Name: "prod", Dir: "infra/prod", Plan: &config.Plan{Paths: []string{"*.tf", "../modules/**"}}},
			{Name: "staging", Dir: "infra/staging", Workspace: "staging", Plan: &config.Plan{Paths: []string{"*.tf"}}},
			{Name: "dev", Dir: "infra/dev", Workspace: "dev", Plan: &config.Plan{Paths: []string{"*.tf"}}},
		},
	}
	tests := []struct {
		name string
		cmd  *command.Apply
		// files changed by the pull request
		files []string
		// applied is the project apply goes on to, or "" when it applies none.
		applied       string
		artifactNames []string
		expectErr     error
	}{
		{
			name:          "a project changed only through plan.paths outside its dir",
			cmd:           &command.Apply{Project: "prod"},
			files:         []string{"infra/modules/vpc/main.tf"},
			applied:       "prod",
			artifactNames: []string{"mu_prod__1_test-sha"},
			expectErr:     errNotFoundPlanFile,
		},
		{
			name:      "a project this pull request does not change",
			cmd:       &command.Apply{Project: "dev"},
			files:     []string{"infra/prod/main.tf"},
			applied:   "",
			expectErr: nil,
		},
		{
			name:          "-w narrows the changed projects to the workspace",
			cmd:           &command.Apply{Workspace: "staging"},
			files:         []string{"infra/prod/main.tf", "infra/staging/main.tf"},
			applied:       "staging",
			artifactNames: []string{"mu_staging_staging_1_test-sha"},
			expectErr:     errNotFoundPlanFile,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			app, m := newTestAppAndMock(ctrl)
			ctx := context.Background()

			m.github.EXPECT().CreateLabel(ctx, "mu_in_progress_1", "commit: test-sha", "").Return(nil)
			m.github.EXPECT().AddPullRequestLabels(ctx, 1, []string{"mu_in_progress_1"}).Return(nil)
			m.github.EXPECT().ListFiles(ctx, 1).Return(tt.files, nil)
			m.github.EXPECT().ListReviews(ctx, 1).Return(github.Reviews{}, nil)
			if tt.applied == "" {
				m.github.EXPECT().CreateIssueComment(ctx, 1, "The specified project could not be found.").Return(nil)
			} else {
				m.github.EXPECT().MultiGetArtifactsByNames(ctx, tt.artifactNames).Return(github.Artifacts{}, nil)
				// tfApply locks the project, finds no plan file, comments and sets the statuses.
				m.github.EXPECT().FindPullRequestByLabel(ctx, "mu_lock_"+tt.applied).Return(&github.PullRequest{Number: 1}, nil)
				m.github.EXPECT().CreateCommitStatus(ctx, gomock.Any()).Return(nil).Times(2)
				m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Any()).Return(nil)
			}
			m.github.EXPECT().DeleteLabel(ctx, "mu_in_progress_1").Return(nil)

			err := app.executeTerraformApply(ctx, 1, "test-sha", cfg, tt.cmd)
			if tt.expectErr != nil {
				require.ErrorIs(t, err, tt.expectErr)
				return
			}
			require.NoError(t, err)
		})
	}
}
