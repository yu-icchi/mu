package app

import (
	"context"
	"fmt"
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
	pr := &github.PullRequest{Number: 1, DefaultBranch: "main", BaseBranch: "release", MergeableState: mergeableState}
	for _, label := range labels {
		pr.Labels = append(pr.Labels, &github.Label{Name: label})
	}
	return pr
}

// notCancelled matches a context that still works for requests. What mu cleans up at the end needs
// one, also when the run was cancelled.
var notCancelled = gomock.Cond(func(ctx context.Context) bool { return ctx.Err() == nil })

// testCommenter is the author of the comments that newTestComment returns.
const testCommenter = "alice"

// newTestComment returns the event for a new comment on pull request #1.
func newTestComment(body string) *github.IssueCommentEvent {
	return &github.IssueCommentEvent{IssueCommentEvent: githubv3.IssueCommentEvent{
		Action: new(github.Created),
		Issue:  &githubv3.Issue{Number: new(1)},
		Comment: &githubv3.IssueComment{
			ID: new(int64(10)), Body: new(body), User: &githubv3.User{Login: new(testCommenter)},
		},
	}}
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

	t.Run("mu unlock runs on a pull request waiting for reviews", func(t *testing.T) {
		t.Parallel()
		ctrl := gomock.NewController(t)
		app, m := newTestAppAndMock(ctrl)
		app.configPath = configPath
		app.allowCommands = []string{"plan", "unlock"}
		ctx := context.Background()
		m.github.EXPECT().CanPush(ctx, testCommenter).Return(true, nil)
		// Fetched once for the mergeable check and once by executeUnlock.
		m.github.EXPECT().GetPullRequest(ctx, 1).Return(newTestPullRequest("blocked", "mu_lock_prod"), nil).Times(2)
		m.github.EXPECT().ListFiles(ctx, 1).Return([]string{"README.md"}, nil)
		expectUnlocked(ctx, m, "prod")
		expectPlansDeleted(ctx, m, "mu_prod__1")
		m.github.EXPECT().DeleteLabel(ctx, "mu_in_progress_1").Return(nil)

		require.NoError(t, app.executeIssueCommentEvent(ctx, newTestComment("mu unlock")))
	})

	blockers := []string{"a required review is missing", "the required check `test` has not succeeded"}
	tests := []struct {
		command string
		state   string
		// blockers are the reasons why GitHub blocks the pull request.
		blockers []string
		// comment is a part of the comment that explains why the command does not run, or "" if it does.
		comment string
	}{
		{command: "mu plan", state: "blocked"},
		{command: "mu plan", state: "behind"},
		{command: "mu plan", state: "draft"},
		{command: "mu plan", state: "unknown"},
		{command: "mu plan", state: "dirty", comment: "- it has conflicts with the base branch\n"},
		{command: "mu apply", state: "dirty", comment: "- it has conflicts with the base branch\n"},
		{command: "mu import -p prod addr id", state: "blocked"},
		{
			command: "mu import -p prod addr id", state: "blocked", blockers: blockers,
			comment: "- a required review is missing\n- the required check `test` has not succeeded\n",
		},
		{command: "mu state -p prod rm addr", state: "unstable"},
		{command: "mu state -p prod rm addr", state: "behind", comment: "- it is not up to date with the base branch\n"},
		{command: "mu state -p prod rm addr", state: "unknown", comment: "- GitHub is still checking"},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s, %s, %d blockers", tt.command, tt.state, len(tt.blockers)), func(t *testing.T) {
			t.Parallel()
			app, m := newTestAppAndMock(gomock.NewController(t))
			app.configPath = configPath
			app.repoDir = t.TempDir()
			app.allowCommands = []string{"plan", "apply", "import", "state"}
			ctx := context.Background()
			pr := newTestPullRequest(tt.state)
			pr.HeadSHA = testCommits[0]
			m.github.EXPECT().CanPush(ctx, testCommenter).Return(true, nil)
			m.github.EXPECT().GetPullRequest(ctx, 1).Return(pr, nil)
			m.github.EXPECT().MergeBlockers(ctx, 1, testCommits[0], gomock.Any()).Return(tt.blockers, nil).MaxTimes(1)

			if tt.comment != "" {
				m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Cond(func(body string) bool {
					return strings.HasPrefix(body, "<!-- mu:") && strings.Contains(body, " was not run, because") &&
						strings.Contains(body, tt.comment)
				})).Return(nil)
				require.ErrorIs(t, app.executeIssueCommentEvent(ctx, newTestComment(tt.command)), errNotMergeable)
				return
			}
			// The command goes on. The error ends it here.
			m.github.EXPECT().CreateLabel(ctx, "mu_in_progress_1", gomock.Any(), "").Return(assert.AnError)
			require.ErrorIs(t, app.executeIssueCommentEvent(ctx, newTestComment(tt.command)), assert.AnError)
		})
	}

	t.Run("nothing runs when the blockers cannot be read", func(t *testing.T) {
		t.Parallel()
		app, m := newTestAppAndMock(gomock.NewController(t))
		app.configPath = configPath
		app.allowCommands = []string{"import"}
		ctx := context.Background()
		m.github.EXPECT().CanPush(ctx, testCommenter).Return(true, nil)
		m.github.EXPECT().GetPullRequest(ctx, 1).Return(newTestPullRequest("blocked"), nil)
		m.github.EXPECT().MergeBlockers(ctx, 1, "", gomock.Any()).Return(nil, assert.AnError)

		require.ErrorIs(t, app.executeIssueCommentEvent(ctx, newTestComment("mu import addr id")), assert.AnError)
	})

	t.Run("mu help runs on a pull request with conflicts", func(t *testing.T) {
		t.Parallel()
		app, m := newTestAppAndMock(gomock.NewController(t))
		app.configPath = configPath
		ctx := context.Background()
		m.github.EXPECT().GetPullRequest(ctx, 1).Return(newTestPullRequest("dirty"), nil)
		m.github.EXPECT().CreateIssueComment(ctx, 1, app.helpMessage()).Return(nil)

		require.NoError(t, app.executeIssueCommentEvent(ctx, newTestComment("mu help")))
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
	m.github.EXPECT().DeleteLabel(notCancelled, "mu_in_progress_1").Return(nil)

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
	const configYAML = "version: 1\nprojects: []\n"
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
			app.allowCommands = []string{"plan", "apply"}
			app.repoDir = newTestRepo(t, tt.checkedOut)
			app.configPath = filepath.Join(app.repoDir, "mu.yaml")
			require.NoError(t, os.WriteFile(app.configPath, []byte(configYAML), 0o600))
			ctx := context.Background()
			pr := newTestPullRequest("clean")
			pr.HeadSHA = latest
			if tt.command == "mu apply" {
				m.github.EXPECT().GetFile(ctx, "mu.yaml", "main").Return([]byte(configYAML), nil)
			}
			m.github.EXPECT().CanPush(ctx, testCommenter).Return(true, nil)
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

			err := app.executeIssueCommentEvent(ctx, newTestComment(tt.command))
			if tt.outdated {
				require.ErrorIs(t, err, errOutdatedCheckout)
				return
			}
			require.ErrorIs(t, err, assert.AnError)
		})
	}
}

// The config file that is checked out is the one of the pull request, so the pull request could
// otherwise lower the number of approvals that it needs.
func TestApp_executeIssueCommentEvent_applyConditionsOfDefaultBranch(t *testing.T) {
	t.Parallel()
	const (
		noApprovals = `version: 1
projects:
  - name: prod
    dir: infra/prod
    plan:
      paths: ["*.tf"]
`
		twoApprovals = noApprovals + `    apply:
      require_approvals: 2
`
		// It is prod under another name, without its required approvals.
		renamed = `version: 1
projects:
  - name: production
    dir: infra/prod
    plan:
      paths: ["*.tf"]
`
	)
	tests := []struct {
		name string
		// checkedOut is the config file of the pull request, and trusted the one on the default branch.
		checkedOut, trusted string
		trustedErr          error
		// comment is a part of the comment that explains why nothing is applied.
		comment string
		err     error
	}{
		{
			name:       "the pull request removes the required approvals",
			checkedOut: noApprovals,
			trusted:    twoApprovals,
			comment:    "At least 2 approvals are required",
			err:        errApprovalsRequired,
		},
		{
			name:       "the pull request renames the project",
			checkedOut: renamed,
			trusted:    twoApprovals,
			comment:    "At least 2 approvals are required",
			err:        errApprovalsRequired,
		},
		{
			// It goes on to lock the project, which another pull request has locked.
			name:       "required approvals that the pull request adds do not count yet",
			checkedOut: twoApprovals,
			trusted:    noApprovals,
			comment:    "This project is currently locked by PR: #2",
			err:        errAlreadyLocked,
		},
		{
			name:       "the default branch has no config file",
			checkedOut: noApprovals,
			trustedErr: github.ErrNotFound,
			comment:    "`.github/mu.yaml` does not exist on the default branch (`main`)",
			err:        errNoDefaultConfig,
		},
		{
			name:       "the config file on the default branch is invalid",
			checkedOut: noApprovals,
			trusted:    twoApprovals + "      require_approval: 2\n",
			err:        config.ErrInvalidConfig,
		},
		{
			name:       "the config file on the default branch cannot be read",
			checkedOut: noApprovals,
			trustedErr: assert.AnError,
			err:        assert.AnError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app, m := newTestAppAndMock(gomock.NewController(t))
			app.allowCommands = []string{"apply"}
			app.repoDir = t.TempDir()
			app.configPath = filepath.Join(app.repoDir, ".github", "mu.yaml")
			require.NoError(t, os.Mkdir(filepath.Dir(app.configPath), 0o700))
			require.NoError(t, os.WriteFile(app.configPath, []byte(tt.checkedOut), 0o600))
			ctx := context.Background()

			m.github.EXPECT().CanPush(ctx, testCommenter).Return(true, nil)
			m.github.EXPECT().GetPullRequest(ctx, 1).Return(newTestPullRequest("clean"), nil)
			m.github.EXPECT().GetFile(ctx, ".github/mu.yaml", "main").Return([]byte(tt.trusted), tt.trustedErr)
			// Terraform is not expected to run, and no plan to be downloaded.
			m.github.EXPECT().CreateLabel(ctx, "mu_in_progress_1", gomock.Any(), "").Return(nil).AnyTimes()
			m.github.EXPECT().AddPullRequestLabels(ctx, 1, []string{"mu_in_progress_1"}).Return(nil).AnyTimes()
			m.github.EXPECT().DeleteLabel(notCancelled, "mu_in_progress_1").Return(nil).AnyTimes()
			m.github.EXPECT().ListFiles(ctx, 1).Return([]string{"infra/prod/main.tf"}, nil).AnyTimes()
			m.github.EXPECT().ListReviews(ctx, 1).Return(nil, nil).AnyTimes()
			m.github.EXPECT().MultiGetArtifactsByNames(ctx, gomock.Any()).DoAndReturn(
				func(_ context.Context, names []string) (github.Artifacts, error) {
					return github.Artifacts{names[0]: {ID: 1, Name: names[0]}}, nil
				}).AnyTimes()
			m.github.EXPECT().FindPullRequestByLabel(ctx, gomock.Any()).Return(&github.PullRequest{Number: 2}, nil).AnyTimes()
			m.github.EXPECT().CreateCommitStatus(ctx, gomock.Any()).Return(nil).AnyTimes()
			m.github.EXPECT().SucceededStatuses(ctx, gomock.Any()).Return(nil, nil).AnyTimes()
			var comments []string
			m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Any()).DoAndReturn(
				func(_ context.Context, _ int, body string) error {
					comments = append(comments, body)
					return nil
				}).AnyTimes()

			err := app.executeIssueCommentEvent(ctx, newTestComment("mu apply"))
			require.ErrorIs(t, err, tt.err)
			if tt.comment == "" {
				assert.Empty(t, comments)
				return
			}
			require.Len(t, comments, 1)
			assert.Contains(t, comments[0], tt.comment)
		})
	}
}

func TestApp_configPathInRepo(t *testing.T) {
	t.Parallel()
	repoDir := t.TempDir()
	tests := []struct {
		configPath string
		expect     string
		err        error
	}{
		{configPath: ".github/mu.yaml", expect: ".github/mu.yaml"},
		{configPath: "./.github/../mu.yaml", expect: "mu.yaml"},
		{configPath: filepath.Join(repoDir, ".github", "mu.yaml"), expect: ".github/mu.yaml"},
		{configPath: "../mu.yaml", err: errConfigOutsideRepo},
		{configPath: filepath.Join(filepath.Dir(repoDir), "mu.yaml"), err: errConfigOutsideRepo},
	}
	for _, tt := range tests {
		t.Run(tt.configPath, func(t *testing.T) {
			t.Parallel()
			app := &App{configPath: tt.configPath, repoDir: repoDir}
			path, err := app.configPathInRepo()
			require.ErrorIs(t, err, tt.err)
			assert.Equal(t, tt.expect, path)
		})
	}
}

func TestApp_executeIssueCommentEvent_writeAccess(t *testing.T) {
	t.Parallel()
	newApp := func(t *testing.T) (*App, *mock) {
		app, m := newTestAppAndMock(gomock.NewController(t))
		app.allowCommands = []string{"plan", "apply", "unlock", "import"}
		app.emojiReaction = "+1"
		return app, m
	}

	// state is not in allowCommands, which is no reason to answer more than the others get.
	for _, cmd := range []string{"plan", "apply", "unlock", "import", "state"} {
		t.Run("mu "+cmd+" does not run without write access", func(t *testing.T) {
			t.Parallel()
			app, m := newApp(t)
			ctx := context.Background()
			m.github.EXPECT().CanPush(ctx, testCommenter).Return(false, nil)
			// Nothing else is expected, not even the reaction.
			m.github.EXPECT().CreateIssueComment(ctx, 1,
				":x: `mu "+cmd+"` was not run, because `alice` does not have write access to this repository.").Return(nil)

			body := map[string]string{"import": "mu import addr id", "state": "mu state rm addr"}[cmd]
			if body == "" {
				body = "mu " + cmd
			}
			require.ErrorIs(t, app.executeIssueCommentEvent(ctx, newTestComment(body)), errNoWriteAccess)
		})
	}

	t.Run("nothing runs when the access cannot be checked", func(t *testing.T) {
		t.Parallel()
		app, m := newApp(t)
		ctx := context.Background()
		m.github.EXPECT().CanPush(ctx, testCommenter).Return(false, assert.AnError)

		require.ErrorIs(t, app.executeIssueCommentEvent(ctx, newTestComment("mu apply")), assert.AnError)
	})

	t.Run("mu help runs for everyone", func(t *testing.T) {
		t.Parallel()
		app, m := newApp(t)
		app.configPath = filepath.Join(t.TempDir(), "mu.yaml")
		require.NoError(t, os.WriteFile(app.configPath, []byte("version: 1\nprojects: []\n"), 0o600))
		ctx := context.Background()
		m.github.EXPECT().CreateIssueCommentReaction(ctx, int64(10), "+1").Return(nil)
		m.github.EXPECT().GetPullRequest(ctx, 1).Return(newTestPullRequest("clean"), nil)
		m.github.EXPECT().CreateIssueComment(ctx, 1, app.helpMessage()).Return(nil)

		require.NoError(t, app.executeIssueCommentEvent(ctx, newTestComment("mu help")))
	})
}
