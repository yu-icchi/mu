package app

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/yu-icchi/mu/pkg/action"
	"github.com/yu-icchi/mu/pkg/command"
	"github.com/yu-icchi/mu/pkg/config"
	"github.com/yu-icchi/mu/pkg/github"
	"github.com/yu-icchi/mu/pkg/terraform"
)

func TestApp_updateApplyStatus(t *testing.T) {
	t.Parallel()
	projects := config.Projects{{Name: "prod"}, {Name: "dev"}}
	tests := []struct {
		name     string
		projects config.Projects
		// succeeded are the statuses that earlier runs left.
		succeeded map[string]bool
		applied   map[string]bool
		expect    github.Status
		desc      string
	}{
		{name: "no project", expect: github.SuccessStatus, desc: "No project to apply."},
		{name: "nothing is applied", projects: projects, expect: github.PendingStatus, desc: "0 of 2 projects applied."},
		{
			name: "one is applied by this run", projects: projects,
			applied: map[string]bool{"prod": true},
			expect:  github.PendingStatus, desc: "1 of 2 projects applied.",
		},
		{
			name: "the other one was applied by an earlier run", projects: projects,
			succeeded: map[string]bool{"mu/apply: dev": true},
			applied:   map[string]bool{"prod": true},
			expect:    github.SuccessStatus, desc: "2 of 2 projects applied.",
		},
		{
			name: "this run counts more than an earlier one", projects: projects,
			succeeded: map[string]bool{"mu/apply: prod": true, "mu/apply: dev": true},
			applied:   map[string]bool{"prod": false},
			expect:    github.PendingStatus, desc: "1 of 2 projects applied.",
		},
		{
			name: "other statuses do not count", projects: projects,
			succeeded: map[string]bool{"mu/apply": true, "mu/plan: prod": true, "mu/plan: dev": true, "prod": true},
			applied:   map[string]bool{"staging": true},
			expect:    github.PendingStatus, desc: "0 of 2 projects applied.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app, m := newTestAppAndMock(gomock.NewController(t))
			app.allowCommands = []string{"plan", "apply"}
			ctx := context.Background()
			m.github.EXPECT().SucceededStatuses(ctx, "test-sha").Return(tt.succeeded, nil)
			m.github.EXPECT().CreateCommitStatus(ctx, gomock.Any()).DoAndReturn(
				func(_ context.Context, status *github.CommitStatus) error {
					assert.Equal(t, "test-sha", status.Sha)
					assert.Equal(t, "mu/apply", status.Context)
					assert.Equal(t, tt.expect.String(), status.Status.String())
					assert.Equal(t, tt.desc, status.Desc)
					return nil
				})

			require.NoError(t, app.updateApplyStatus(ctx, "test-sha", tt.projects, tt.applied))
		})
	}

	t.Run("mu apply is not enabled", func(t *testing.T) {
		t.Parallel()
		// Nothing is expected: no mu apply would ever complete a status.
		app, _ := newTestAppAndMock(gomock.NewController(t))
		app.allowCommands = []string{"plan"}
		require.NoError(t, app.updateApplyStatus(context.Background(), "test-sha", projects, nil))
		require.NoError(t, app.updateNotAppliedStatus(context.Background(), "test-sha", "prod", true))
	})
}

func TestIsApplyStatus(t *testing.T) {
	t.Parallel()
	for name, expect := range map[string]bool{
		"mu/apply": true, "mu/apply: prod": true, "mu/plan: prod": false, "mu/apply-check": false, "test": false,
	} {
		assert.Equal(t, expect, isApplyStatus(name), name)
	}
}

// testCommands runs commands on a pull request and keeps the commit statuses and the plans between them, so that
// a test can run one after the other.
type testCommands struct {
	app      *App
	m        *mock
	cfg      *config.Config
	pr       *github.PullRequest
	statuses map[string]*github.CommitStatus
	plans    savedPlans
	// infos are the files that the artifacts have besides the plan files, by the directory of the project.
	infos map[string][]byte
	// changes are those of the base branch since the plan, and compared the commit that it is asked for.
	changes    *github.BranchChanges
	changesErr error
	compared   string
	comments   []string
	// empty are the projects whose plan has no changes, and failed those whose plan or apply fails.
	empty, failed []string
}

func newTestCommands(t *testing.T) *testCommands {
	t.Setenv("GITHUB_OUTPUT", filepath.Join(t.TempDir(), "output"))
	app, m := newTestAppAndMock(gomock.NewController(t))
	app.uploadArtifactDir = filepath.Join(t.TempDir(), "upload")
	app.allowCommands = []string{"plan", "apply", "import", "state"}
	cfg, files := newTestProjects(t)
	r := &testCommands{
		app: app, m: m, cfg: cfg, pr: newTestPullRequest("clean"),
		statuses: map[string]*github.CommitStatus{},
		infos:    map[string][]byte{},
		changes:  &github.BranchChanges{HasCommit: true, IsComplete: true},
	}
	r.pr.HeadSHA = testCommits[1]
	app.repoDir = newTestRepo(t, r.pr.HeadSHA)

	anyCtx := gomock.Any()
	gh := m.github.EXPECT()
	gh.CreateLabel(anyCtx, "mu_in_progress_1", gomock.Any(), "").Return(nil).AnyTimes()
	gh.AddPullRequestLabels(anyCtx, 1, gomock.Any()).Return(nil).AnyTimes()
	gh.DeleteLabel(anyCtx, "mu_in_progress_1").Return(nil).AnyTimes()
	gh.ListFiles(anyCtx, 1).Return(files, nil).AnyTimes()
	gh.ListReviews(anyCtx, 1).Return(nil, nil).AnyTimes()
	gh.ListPullRequestComments(anyCtx, 1).Return(nil, nil).AnyTimes()
	gh.FindPullRequestByLabel(anyCtx, gomock.Any()).Return(&github.PullRequest{Number: 1}, nil).AnyTimes()
	gh.CreateIssueComment(anyCtx, 1, gomock.Any()).DoAndReturn(func(_ context.Context, _ int, body string) error {
		r.comments = append(r.comments, body)
		return nil
	}).AnyTimes()
	gh.CreateCommitStatus(anyCtx, gomock.Any()).DoAndReturn(func(_ context.Context, status *github.CommitStatus) error {
		assert.Equal(t, r.pr.HeadSHA, status.Sha)
		r.statuses[status.Context] = status
		return nil
	}).AnyTimes()
	gh.SucceededStatuses(anyCtx, gomock.Any()).DoAndReturn(func(_ context.Context, sha string) (map[string]bool, error) {
		assert.Equal(t, r.pr.HeadSHA, sha)
		succeeded := map[string]bool{}
		for name, status := range r.statuses {
			if status.Status == github.SuccessStatus {
				succeeded[name] = true
			}
		}
		return succeeded, nil
	}).AnyTimes()
	gh.MultiGetArtifactsByNames(anyCtx, gomock.Any()).DoAndReturn(
		func(ctx context.Context, names []string) (github.Artifacts, error) { return r.plans.get(ctx, names) }).AnyTimes()
	gh.DeleteArtifactsByNames(anyCtx, gomock.Any()).DoAndReturn(func(ctx context.Context, names []string) error {
		return r.plans.delete(ctx, func(name string) bool { return slices.Contains(names, name) })
	}).AnyTimes()
	gh.DeleteArtifacts(anyCtx, gomock.Any()).DoAndReturn(
		func(ctx context.Context, match func(string) bool) error { return r.plans.delete(ctx, match) }).AnyTimes()
	gh.DownloadArtifact(anyCtx, gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	gh.ListBranchChanges(anyCtx, gomock.Any(), "release").DoAndReturn(
		func(_ context.Context, commit, _ string) (*github.BranchChanges, error) {
			r.compared = commit
			return r.changes, r.changesErr
		}).AnyTimes()
	m.archive.EXPECT().Decompress(gomock.Any(), gomock.Any()).DoAndReturn(func(dir, src string) error {
		if r.infos[dir] == nil {
			return nil
		}
		return os.WriteFile(strings.TrimSuffix(src, ".zip")+".json", r.infos[dir], 0o600)
	}).AnyTimes()

	tf := m.terraform.EXPECT()
	tf.Setup(anyCtx).Return(nil).AnyTimes()
	tf.CompareVersion(anyCtx, "").Return(nil).AnyTimes()
	tf.Init(anyCtx, gomock.Any(), gomock.Any()).Return(&terraform.Output{}, nil).AnyTimes()
	tf.SwitchWorkspace(anyCtx, "").Return(nil).AnyTimes()
	tf.Import(anyCtx, gomock.Any(), gomock.Any()).Return(&terraform.ImportOutput{}, nil).AnyTimes()
	tf.StateRm(anyCtx, gomock.Any(), gomock.Any()).Return(&terraform.StateRmOutput{}, nil).AnyTimes()
	tf.Plan(anyCtx, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, params *terraform.PlanParams, _ ...terraform.Option) (*terraform.Output, error) {
			project := strings.TrimSuffix(params.Out, "__1.tfplan")
			if slices.Contains(r.failed, project) {
				return &terraform.Output{HasError: true}, nil
			}
			// The action uploads the plan file in its next step.
			r.plans = append(r.plans, "mu_"+project+"__1_"+r.pr.HeadSHA)
			return &terraform.Output{IsEmptyPlan: slices.Contains(r.empty, project)}, nil
		}).AnyTimes()
	tf.Apply(anyCtx, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, params *terraform.ApplyParams, _ ...terraform.Option) (*terraform.Output, error) {
			project := strings.TrimSuffix(params.PlanFilePath, "__1.tfplan")
			return &terraform.Output{HasError: slices.Contains(r.failed, project)}, nil
		}).AnyTimes()
	return r
}

func (r *testCommands) autoPlan() error {
	defer r.upload()
	return r.app.executeTerraformAutoPlan(context.Background(), 1, r.pr.HeadSHA, r.cfg)
}

func (r *testCommands) plan(project string) error {
	defer r.upload()
	return r.app.executeTerraformPlan(context.Background(), 1, r.pr.HeadSHA, r.cfg, &command.Plan{Project: project})
}

// upload takes the files for the artifacts away, since mu apply runs on another machine.
func (r *testCommands) upload() {
	for _, project := range r.cfg.Projects {
		path := filepath.Join(project.Dir, project.Name+"__1.tfplan.json")
		if info, err := os.ReadFile(path); err == nil {
			r.infos[project.Dir] = info
			_ = os.Remove(path)
		}
	}
}

func (r *testCommands) apply(project string) error {
	return r.app.executeTerraformApply(context.Background(), r.pr, r.cfg, &command.Apply{Project: project})
}

// applyStatuses returns the state of each mu apply status, and the description of the overall one.
func (r *testCommands) applyStatuses() map[string]string {
	statuses := map[string]string{}
	for name, status := range r.statuses {
		if project, ok := strings.CutPrefix(name, "mu/apply: "); ok {
			statuses[project] = status.Status.String()
		}
	}
	if overall := r.statuses["mu/apply"]; overall != nil {
		statuses[""] = overall.Status.String() + ": " + overall.Desc
	}
	return statuses
}

func TestApp_applyStatuses(t *testing.T) {
	const allApplied = "success: 3 of 3 projects applied."

	t.Run("applied one after the other", func(t *testing.T) {
		r := newTestCommands(t)
		require.NoError(t, r.autoPlan())
		planned := map[string]string{
			"prod": "pending", "staging": "pending", "dev": "pending", "": "pending: 0 of 3 projects applied.",
		}
		assert.Equal(t, planned, r.applyStatuses())

		require.NoError(t, r.apply("prod"))
		assert.Equal(t, map[string]string{
			"prod": "success", "staging": "pending", "dev": "pending", "": "pending: 1 of 3 projects applied.",
		}, r.applyStatuses())

		r.failed = []string{"dev"}
		require.ErrorIs(t, r.apply(""), errApplyFailed)
		assert.Equal(t, map[string]string{
			"prod": "success", "staging": "success", "dev": "failure", "": "pending: 2 of 3 projects applied.",
		}, r.applyStatuses())

		r.failed = nil
		require.NoError(t, r.apply(""))
		applied := map[string]string{"prod": "success", "staging": "success", "dev": "success", "": allApplied}
		assert.Equal(t, applied, r.applyStatuses())

		// There is no plan left. That does not undo what was applied, whether or not the conditions still hold.
		require.ErrorIs(t, r.apply(""), errNotFoundPlanFile)
		assert.Equal(t, applied, r.applyStatuses())
		r.cfg.Projects[0].Apply = &config.Apply{RequireApprovals: 1}
		require.ErrorIs(t, r.apply(""), errNotFoundPlanFile)
		assert.Equal(t, applied, r.applyStatuses())
	})

	t.Run("a new plan after the apply has to be applied too", func(t *testing.T) {
		r := newTestCommands(t)
		require.NoError(t, r.autoPlan())
		require.NoError(t, r.apply(""))
		require.Equal(t, allApplied, r.applyStatuses()[""])

		require.NoError(t, r.plan("staging"))
		assert.Equal(t, map[string]string{
			"prod": "success", "staging": "pending", "dev": "success", "": "pending: 2 of 3 projects applied.",
		}, r.applyStatuses())
		r.empty = []string{"staging"}
		require.NoError(t, r.plan("staging"))
		assert.Equal(t, allApplied, r.applyStatuses()[""])
	})

	t.Run("plans without changes need no apply, failed ones do", func(t *testing.T) {
		r := newTestCommands(t)
		r.empty, r.failed = []string{"prod", "staging"}, []string{"dev"}
		require.ErrorIs(t, r.autoPlan(), errPlanFailed)
		assert.Equal(t, map[string]string{
			"prod": "success", "staging": "success", "dev": "pending", "": "pending: 2 of 3 projects applied.",
		}, r.applyStatuses())
	})

	t.Run("projects without plan.auto count", func(t *testing.T) {
		r := newTestCommands(t)
		r.cfg.Projects[0].Plan.Auto = false
		r.empty = []string{"staging", "dev"}
		require.NoError(t, r.autoPlan())
		assert.Equal(t, "pending: 2 of 3 projects applied.", r.applyStatuses()[""])

		for _, project := range r.cfg.Projects {
			project.Plan.Auto = false
		}
		clear(r.statuses)
		require.NoError(t, r.autoPlan())
		assert.Equal(t, map[string]string{"": "pending: 0 of 3 projects applied."}, r.applyStatuses())
	})

	t.Run("import and state rm change what is applied", func(t *testing.T) {
		ctx := context.Background()
		for name, run := range map[string]func(r *testCommands) error{
			"import": func(r *testCommands) error {
				return r.app.executeTerraformImport(ctx, 1, r.pr.HeadSHA, r.cfg, &command.Import{Project: "prod"})
			},
			"state rm": func(r *testCommands) error {
				return r.app.executeTerraformStateRm(ctx, 1, r.pr.HeadSHA, r.cfg, &command.StateRm{Project: "prod"})
			},
		} {
			t.Run(name, func(t *testing.T) {
				r := newTestCommands(t)
				r.empty = []string{"prod", "staging", "dev"}
				require.NoError(t, r.autoPlan())
				require.Equal(t, allApplied, r.applyStatuses()[""])

				require.NoError(t, run(r))
				assert.Equal(t, map[string]string{
					"prod": "pending", "staging": "success", "dev": "success", "": "pending: 2 of 3 projects applied.",
				}, r.applyStatuses())
			})
		}

		t.Run("not a dry run", func(t *testing.T) {
			r := newTestCommands(t)
			r.empty = []string{"prod", "staging", "dev"}
			require.NoError(t, r.autoPlan())
			cmd := &command.StateRm{Project: "prod", DryRun: true}
			require.NoError(t, r.app.executeTerraformStateRm(ctx, 1, r.pr.HeadSHA, r.cfg, cmd))
			assert.Equal(t, allApplied, r.applyStatuses()[""])
		})
	})
}

func TestApp_executeTerraformApply_mergeable(t *testing.T) {
	tests := []struct {
		name string
		// notRequired are the projects with require_mergeable: false.
		notRequired []string
		state       string
		blockers    []string
		err         error
		// applied are the projects that are applied. The plans of the others are kept.
		applied []string
		comment string
	}{
		{name: "mergeable", state: "clean", applied: []string{"prod", "staging", "dev"}},
		{name: "blocked by mu apply only", state: "blocked", applied: []string{"prod", "staging", "dev"}},
		{
			name: "blocked", state: "blocked", blockers: []string{"a required review is missing"},
			err: errNotMergeable, comment: "\n:x: `mu apply` was not run, because the pull request cannot be merged:\n\n- a required review is missing\n",
		},
		{name: "behind", state: "behind", err: errNotMergeable, comment: "- it is not up to date with the base branch\n"},
		{name: "draft", state: "draft", err: errNotMergeable, comment: "- it is a draft\n"},
		{
			name: "no project requires it", state: "blocked", blockers: []string{"a required review is missing"},
			notRequired: []string{"prod", "staging", "dev"}, applied: []string{"prod", "staging", "dev"},
		},
		{
			name: "one project requires it", state: "blocked", blockers: []string{"a required review is missing"},
			notRequired: []string{"prod", "dev"}, applied: []string{"prod"},
			err: errNotMergeable, comment: "- a required review is missing\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newTestCommands(t)
			for _, project := range r.cfg.Projects {
				if slices.Contains(tt.notRequired, project.Name) {
					project.Apply = &config.Apply{RequireMergeable: new(false)}
				}
			}
			require.NoError(t, r.autoPlan())
			r.comments = nil
			r.pr.MergeableState = tt.state
			// It is asked for at most once, not for each project.
			r.m.github.EXPECT().MergeBlockers(gomock.Any(), 1, testCommits[1], gomock.Any()).DoAndReturn(
				func(_ context.Context, _ int, _ string, isOwn func(string) bool) ([]string, error) {
					assert.True(t, isOwn("mu/apply"))
					assert.False(t, isOwn("mu/plan: prod"))
					return tt.blockers, nil
				}).MaxTimes(1)

			require.ErrorIs(t, r.apply(""), tt.err)
			statuses := r.applyStatuses()
			delete(statuses, "")
			maps.DeleteFunc(statuses, func(_, state string) bool { return state != "success" })
			assert.ElementsMatch(t, tt.applied, slices.Collect(maps.Keys(statuses)))
			assert.Len(t, r.plans, 3-len(tt.applied))
			if tt.comment == "" {
				assert.NotContains(t, strings.Join(r.comments, "\n"), "was not run")
				return
			}
			last := r.comments[len(r.comments)-1]
			assert.True(t, strings.HasPrefix(last, muApplyMeta), "the next apply hides the comment")
			assert.Contains(t, last, tt.comment)
		})
	}
}

func TestApp_executeTerraformAutoPlan_noProject(t *testing.T) {
	t.Parallel()
	for name, statusErr := range map[string]error{
		"the status is set": nil,
		// The token of a pull request from a fork is read-only.
		"the status cannot be set": assert.AnError,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			app, m := newTestAppAndMock(gomock.NewController(t))
			app.allowCommands = []string{"plan", "apply"}
			cfg, _ := newTestProjects(t)
			ctx := context.Background()
			m.github.EXPECT().ListFiles(ctx, 1).Return([]string{"README.md"}, nil)
			m.github.EXPECT().SucceededStatuses(ctx, "test-sha").Return(nil, nil)
			m.github.EXPECT().CreateCommitStatus(ctx, &github.CommitStatus{
				Sha:       "test-sha",
				Status:    github.SuccessStatus,
				TargetURL: action.RunURL(),
				Desc:      "No project to apply.",
				Context:   "mu/apply",
			}).Return(statusErr)

			require.NoError(t, app.executeTerraformAutoPlan(ctx, 1, "test-sha", cfg))
		})
	}
}
