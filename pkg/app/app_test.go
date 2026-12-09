package app

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	githubv3 "github.com/google/go-github/v93/github"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/yu-icchi/mu/pkg/action"
	archiveMock "github.com/yu-icchi/mu/pkg/archive/mock"
	"github.com/yu-icchi/mu/pkg/command"
	"github.com/yu-icchi/mu/pkg/config"
	"github.com/yu-icchi/mu/pkg/github"
	githubMock "github.com/yu-icchi/mu/pkg/github/mock"
	"github.com/yu-icchi/mu/pkg/log"
	tfMock "github.com/yu-icchi/mu/pkg/terraform/mock"
)

type mock struct {
	github    *githubMock.MockGithub
	archive   *archiveMock.MockArchive
	terraform *tfMock.MockTerraform
}

func newMock(ctrl *gomock.Controller) *mock {
	return &mock{
		github:    githubMock.NewMockGithub(ctrl),
		archive:   archiveMock.NewMockArchive(ctrl),
		terraform: tfMock.NewMockTerraform(ctrl),
	}
}

func newTestAppAndMock(ctrl *gomock.Controller) (*App, *mock) {
	mock := newMock(ctrl)
	app := &App{
		terraform:               mock.terraform,
		github:                  mock.github,
		action:                  action.New(io.Discard),
		archiver:                mock.archive,
		configPath:              "",
		defaultTerraformVersion: "",
		uploadArtifactVersion:   "",
		uploadArtifactDir:       "./test-upload-artifact",
		allowCommands:           nil,
		logger:                  log.New(io.Discard),
		release: &Release{
			Version: "test-version",
			Commit:  "test-commit",
			Date:    "test-date",
		},
		disableSummaryLog: false,
		emojiReaction:     "",
	}
	return app, mock
}

type prepare func(ctx context.Context, m *mock, t *testing.T)

func newTestPullRequest(mergeableState string, labels ...string) *github.PullRequest {
	pr := &github.PullRequest{Number: 1, MergeableState: mergeableState}
	for _, label := range labels {
		pr.Labels = append(pr.Labels, &github.Label{Name: label})
	}
	return pr
}

// expectUnlocked expects unlock to release the lock of project held by pull request #1.
func expectUnlocked(ctx context.Context, m *mock, project string) {
	label := "mu_lock_" + project
	m.github.EXPECT().ListPullRequestsByLabel(ctx, label, 2).Return([]*github.PullRequest{{Number: 1}}, nil)
	m.github.EXPECT().DeleteLabel(ctx, label).Return(nil)
	m.github.EXPECT().CreateIssueComment(ctx, 1, ":unlock: Unlocked the `"+project+"` project").Return(nil)
}

func TestApp_executeUnlock(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{
		Projects: []*config.Project{
			{Name: "prod", Dir: "infra/prod", Plan: &config.Plan{Paths: []string{"*.tf"}}},
			{Name: "staging", Dir: "infra/staging", Workspace: "staging", Plan: &config.Plan{Paths: []string{"*.tf"}}},
			{Name: "dev", Dir: "infra/dev", Workspace: "dev", Plan: &config.Plan{Paths: []string{"*.tf"}}},
		},
	}
	tests := []struct {
		name    string
		cmd     *command.Unlock
		pr      *github.PullRequest
		prepare func(ctx context.Context, m *mock)
	}{
		{
			// dev was planned with -p for infra/dev/sub/main.tf, which its plan.paths do not match.
			name: "a lock on a project the changed files do not match is released too",
			cmd:  &command.Unlock{},
			pr:   newTestPullRequest("clean", "mu_lock_dev"),
			prepare: func(ctx context.Context, m *mock) {
				m.github.EXPECT().ListFiles(ctx, 1).Return([]string{"infra/prod/main.tf", "infra/dev/sub/main.tf"}, nil)
				// prod matches the changed files but is not locked by this pull request.
				expectUnlocked(ctx, m, "dev")
				m.github.EXPECT().DeleteArtifactsByNames(ctx, []string{"mu_prod__1", "mu_dev_dev_1"}).Return(nil)
			},
		},
		{
			name: "the run lock is removed even when there is no project to unlock",
			cmd:  &command.Unlock{},
			pr:   newTestPullRequest("clean", "mu_in_progress_1"),
			prepare: func(ctx context.Context, m *mock) {
				m.github.EXPECT().ListFiles(ctx, 1).Return([]string{"README.md"}, nil)
			},
		},
		{
			name: "-w narrows the locks released to the workspace",
			cmd:  &command.Unlock{Workspace: "staging"},
			pr:   newTestPullRequest("clean", "mu_lock_staging", "mu_lock_dev"),
			prepare: func(ctx context.Context, m *mock) {
				m.github.EXPECT().ListFiles(ctx, 1).Return([]string{"README.md"}, nil)
				expectUnlocked(ctx, m, "staging")
				m.github.EXPECT().DeleteArtifactsByNames(ctx, []string{"mu_staging_staging_1"}).Return(nil)
			},
		},
		{
			name: "-p releases only that project",
			cmd:  &command.Unlock{Project: "prod"},
			pr:   newTestPullRequest("clean", "mu_lock_prod", "mu_lock_dev"),
			prepare: func(ctx context.Context, m *mock) {
				expectUnlocked(ctx, m, "prod")
				m.github.EXPECT().DeleteArtifactsByNames(ctx, []string{"mu_prod__1"}).Return(nil)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			app, m := newTestAppAndMock(ctrl)
			ctx := context.Background()
			m.github.EXPECT().GetPullRequest(ctx, 1).Return(tt.pr, nil)
			tt.prepare(ctx, m)
			m.github.EXPECT().DeleteLabel(ctx, "mu_in_progress_1").Return(nil)

			require.NoError(t, app.executeUnlock(ctx, 1, cfg, tt.cmd))
		})
	}
}

func TestApp_executeIssueCommentEvent_mergeable(t *testing.T) {
	t.Parallel()
	configPath := filepath.Join(t.TempDir(), "mu.yaml")
	const configYAML = `version: 1
projects:
  - name: prod
    dir: infra/prod
    plan:
      paths: ["*.tf"]
`
	require.NoError(t, os.WriteFile(configPath, []byte(configYAML), 0o600))
	newEvent := func(body string) *github.IssueCommentEvent {
		return &github.IssueCommentEvent{IssueCommentEvent: githubv3.IssueCommentEvent{
			Action:  new(github.Created),
			Issue:   &githubv3.Issue{Number: new(1)},
			Comment: &githubv3.IssueComment{ID: new(int64(10)), Body: new(body)},
		}}
	}

	t.Run("mu unlock runs on a pull request waiting for reviews", func(t *testing.T) {
		t.Parallel()
		ctrl := gomock.NewController(t)
		app, m := newTestAppAndMock(ctrl)
		app.configPath = configPath
		app.allowCommands = []string{"plan", "unlock"}
		ctx := context.Background()
		// Fetched once for the mergeable check and once by executeUnlock.
		m.github.EXPECT().GetPullRequest(ctx, 1).Return(newTestPullRequest("blocked", "mu_lock_prod"), nil).Times(2)
		m.github.EXPECT().ListFiles(ctx, 1).Return([]string{"README.md"}, nil)
		expectUnlocked(ctx, m, "prod")
		m.github.EXPECT().DeleteArtifactsByNames(ctx, []string{"mu_prod__1"}).Return(nil)
		m.github.EXPECT().DeleteLabel(ctx, "mu_in_progress_1").Return(nil)

		require.NoError(t, app.executeIssueCommentEvent(ctx, newEvent("mu unlock")))
	})

	t.Run("mu plan does not run on a pull request waiting for reviews", func(t *testing.T) {
		t.Parallel()
		ctrl := gomock.NewController(t)
		app, m := newTestAppAndMock(ctrl)
		app.configPath = configPath
		app.allowCommands = []string{"plan", "unlock"}
		ctx := context.Background()
		m.github.EXPECT().GetPullRequest(ctx, 1).Return(newTestPullRequest("blocked", "mu_lock_prod"), nil)

		require.ErrorIs(t, app.executeIssueCommentEvent(ctx, newEvent("mu plan")), errNotMergeable)
	})
}
