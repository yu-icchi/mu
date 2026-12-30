package app

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	githubv3 "github.com/google/go-github/v93/github"
	"github.com/stretchr/testify/assert"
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

// testCommits are commits that pull request #1 had one after the other.
var testCommits = []string{strings.Repeat("a1", 20), strings.Repeat("b2", 20)}

// expectPlansDeleted expects the plans of every commit to be deleted for baseNames, the names of
// their artifacts without the commit, and no other plans.
func expectPlansDeleted(ctx context.Context, m *mock, baseNames ...string) {
	var saved, expect []string
	for _, base := range []string{"mu_prod__1", "mu_staging_staging_1", "mu_dev_dev_1"} {
		names := []string{base, base + "_" + testCommits[0], base + "_" + testCommits[1]}
		saved = append(saved, names...)
		if slices.Contains(baseNames, base) {
			expect = append(expect, names...)
		}
	}
	m.github.EXPECT().DeleteArtifacts(ctx, gomock.Cond(func(match func(string) bool) bool {
		deleted := slices.DeleteFunc(slices.Clone(saved), func(name string) bool { return !match(name) })
		return slices.Equal(expect, deleted)
	})).Return(nil)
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
				expectPlansDeleted(ctx, m, "mu_prod__1", "mu_dev_dev_1")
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
				expectPlansDeleted(ctx, m, "mu_staging_staging_1")
			},
		},
		{
			name: "-p releases only that project",
			cmd:  &command.Unlock{Project: "prod"},
			pr:   newTestPullRequest("clean", "mu_lock_prod", "mu_lock_dev"),
			prepare: func(ctx context.Context, m *mock) {
				expectUnlocked(ctx, m, "prod")
				expectPlansDeleted(ctx, m, "mu_prod__1")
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
		expectPlansDeleted(ctx, m, "mu_prod__1")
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

// Another push may have happened since the event, but the workflow checked out the event's commit.
func TestApp_executePullRequestEvent_plansCommitOfEvent(t *testing.T) {
	t.Parallel()
	app, m := newTestAppAndMock(gomock.NewController(t))
	app.configPath = filepath.Join(t.TempDir(), "mu.yaml")
	const configYAML = `version: 1
projects:
  - name: prod
    dir: infra/prod
    plan:
      auto: true
      paths: ["*.tf"]
`
	require.NoError(t, os.WriteFile(app.configPath, []byte(configYAML), 0o600))
	ctx := context.Background()
	m.github.EXPECT().ListFiles(ctx, 1).Return([]string{"infra/prod/main.tf"}, nil)
	m.github.EXPECT().CreateLabel(ctx, "mu_in_progress_1", "commit: "+testCommits[0], "").Return(nil)
	m.github.EXPECT().AddPullRequestLabels(ctx, 1, []string{"mu_in_progress_1"}).Return(nil)
	// The error ends the run here.
	m.github.EXPECT().DeleteArtifactsByNames(ctx, []string{"mu_prod__1_" + testCommits[0]}).Return(assert.AnError)
	m.github.EXPECT().DeleteLabel(ctx, "mu_in_progress_1").Return(nil)

	event := &github.PullRequestEvent{PullRequestEvent: githubv3.PullRequestEvent{
		Action:      new(github.Synchronize),
		Number:      new(1),
		PullRequest: &githubv3.PullRequest{Head: &githubv3.PullRequestBranch{SHA: new(testCommits[0])}},
	}}
	require.ErrorIs(t, app.executePullRequestEvent(ctx, event), assert.AnError)
}

// newTestRepo returns a repository that has a merge commit of head checked out, or no repository
// when head is empty. The commit itself is enough for mu, so head does not have to exist.
func newTestRepo(t *testing.T, head string) string {
	t.Helper()
	dir := t.TempDir()
	if head == "" {
		return dir
	}
	run := func(stdin string, args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.Output()
		require.NoError(t, err, "git %v", args)
		return strings.TrimSpace(string(out))
	}
	run("", "init", "-q")
	const person = "test <test@example.com> 0 +0000"
	sha := run("tree "+run("", "write-tree")+"\nparent "+strings.Repeat("c3", 20)+"\nparent "+head+
		"\nauthor "+person+"\ncommitter "+person+"\n\nmerge\n", "hash-object", "-t", "commit", "-w", "--stdin")
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte(sha+"\n"), 0o600))
	return dir
}

func TestApp_executeIssueCommentEvent_checkedOutCommit(t *testing.T) {
	t.Parallel()
	configPath := filepath.Join(t.TempDir(), "mu.yaml")
	require.NoError(t, os.WriteFile(configPath, []byte("version: 1\nprojects: []\n"), 0o600))
	latest, previous := testCommits[1], testCommits[0]
	tests := []struct {
		name    string
		command string
		// checkedOut is the commit of the pull request that is checked out, or "" without a repository.
		checkedOut string
		outdated   bool
	}{
		{name: "mu plan with the latest commit", command: "mu plan", checkedOut: latest},
		{name: "mu plan with an earlier commit", command: "mu plan", checkedOut: previous, outdated: true},
		{name: "mu plan without a repository", command: "mu plan"},
		// It applies the saved plan of the latest commit, not the code that is checked out.
		{name: "mu apply with an earlier commit", command: "mu apply", checkedOut: previous},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app, m := newTestAppAndMock(gomock.NewController(t))
			app.configPath = configPath
			app.allowCommands = []string{"plan", "apply"}
			app.repoDir = newTestRepo(t, tt.checkedOut)
			ctx := context.Background()
			pr := newTestPullRequest("clean")
			pr.HeadSHA = latest
			m.github.EXPECT().GetPullRequest(ctx, 1).Return(pr, nil)
			if tt.outdated {
				m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Cond(func(body string) bool {
					return strings.HasPrefix(body, muPlanMeta) && strings.Contains(body, "latest commit ("+latest+")") &&
						strings.Contains(body, "run `mu plan` again")
				})).Return(nil)
			} else {
				// The command goes on. The error ends it here.
				m.github.EXPECT().CreateLabel(ctx, "mu_in_progress_1", "commit: "+latest, "").Return(assert.AnError)
			}

			err := app.executeIssueCommentEvent(ctx, &github.IssueCommentEvent{IssueCommentEvent: githubv3.IssueCommentEvent{
				Action:  new(github.Created),
				Issue:   &githubv3.Issue{Number: new(1)},
				Comment: &githubv3.IssueComment{ID: new(int64(10)), Body: new(tt.command)},
			}})
			if tt.outdated {
				require.ErrorIs(t, err, errOutdatedCheckout)
				return
			}
			require.ErrorIs(t, err, assert.AnError)
		})
	}
}
