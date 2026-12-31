package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/yu-icchi/mu/pkg/command"
	"github.com/yu-icchi/mu/pkg/config"
	"github.com/yu-icchi/mu/pkg/github"
	"github.com/yu-icchi/mu/pkg/terraform"
)

// invalidArtifactNameChars are the characters actions/upload-artifact rejects in artifact names.
// The paths of uploaded files reject the same characters except "/" and "\".
const invalidArtifactNameChars = "\":<>|*?\r\n\\/"

func TestApp_genArtifactName(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		project      string
		workspace    string
		expect       string
		expectPlanFn string
	}{
		{
			name:         "plain name",
			project:      "test",
			workspace:    "default",
			expect:       "mu_test_default_1_" + testCommits[0],
			expectPlanFn: "test_default_1.tfplan",
		},
		{
			name:         "empty workspace",
			project:      "test",
			workspace:    "",
			expect:       "mu_test__1_" + testCommits[0],
			expectPlanFn: "test__1.tfplan",
		},
		{
			name:         "slash in the project name",
			project:      "aws/prod",
			workspace:    "default",
			expect:       "mu_aws%2Fprod_default_1_" + testCommits[0],
			expectPlanFn: "aws%2Fprod_default_1.tfplan",
		},
		{
			name:         "slash in the workspace",
			project:      "test",
			workspace:    "team/a",
			expect:       "mu_test_team%2Fa_1_" + testCommits[0],
			expectPlanFn: "test_team%2Fa_1.tfplan",
		},
		{
			name:         "every rejected character",
			project:      "a\":<>|*?\r\n\\/b",
			workspace:    "default",
			expect:       "mu_a%22%3A%3C%3E%7C%2A%3F%0D%0A%5C%2Fb_default_1_" + testCommits[0],
			expectPlanFn: "a%22%3A%3C%3E%7C%2A%3F%0D%0A%5C%2Fb_default_1.tfplan",
		},
		{
			name:         "percent sign is escaped so that names stay distinct",
			project:      "a%2Fb",
			workspace:    "default",
			expect:       "mu_a%252Fb_default_1_" + testCommits[0],
			expectPlanFn: "a%252Fb_default_1.tfplan",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app := &App{}
			artifactName := app.genArtifactName(tt.project, tt.workspace, 1, testCommits[0])
			planFilename := app.genPlanFilename(tt.project, tt.workspace, 1)
			assert.Equal(t, tt.expect, artifactName)
			assert.Equal(t, tt.expectPlanFn, planFilename)
			assert.False(t, strings.ContainsAny(artifactName, invalidArtifactNameChars), artifactName)
			assert.False(t, strings.ContainsAny(planFilename, invalidArtifactNameChars), planFilename)
		})
	}

	t.Run("a/b and a%2Fb do not share an artifact", func(t *testing.T) {
		t.Parallel()
		app := &App{}
		assert.NotEqual(t,
			app.genArtifactName("a/b", "default", 1, testCommits[0]),
			app.genArtifactName("a%2Fb", "default", 1, testCommits[0]))
	})
}

func TestApp_matchPlanArtifacts(t *testing.T) {
	t.Parallel()
	projects := config.Projects{{Name: "prod"}, {Name: "aws/dev", Workspace: "dev"}}
	match := (&App{}).matchPlanArtifacts(projects, 1)
	tests := []struct {
		name     string
		artifact string
		expect   bool
	}{
		{name: "a commit", artifact: "mu_prod__1_" + testCommits[0], expect: true},
		{name: "another commit", artifact: "mu_prod__1_" + testCommits[1], expect: true},
		{name: "a commit in a SHA-256 repository", artifact: "mu_prod__1_" + strings.Repeat("c3", 32), expect: true},
		{name: "a plan saved by mu v0.0.12", artifact: "mu_prod__1", expect: true},
		{name: "an escaped name", artifact: "mu_aws%2Fdev_dev_1_" + testCommits[0], expect: true},
		{name: "another pull request", artifact: "mu_prod__11_" + testCommits[0]},
		{name: "another project", artifact: "mu_prod2__1_" + testCommits[0]},
		{name: "another workspace", artifact: "mu_prod_blue_1_" + testCommits[0]},
		{name: "not a commit", artifact: "mu_prod__1_report"},
		{name: "another artifact", artifact: "coverage"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.expect, match(tt.artifact))
		})
	}
}

func TestApp_findProjectConfigs(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{
		Projects: []*config.Project{
			{Name: "prod", Dir: "infra/prod", Plan: &config.Plan{Paths: []string{"*.tf", "../modules/**"}}},
			{Name: "staging", Dir: "infra/staging", Workspace: "staging", Plan: &config.Plan{Paths: []string{"*.tf"}}},
			{Name: "dev", Dir: "infra/dev", Workspace: "dev", Plan: &config.Plan{Paths: []string{"*.tf"}}},
		},
	}
	tests := []struct {
		name      string
		project   string
		workspace string
		files     []string
		expect    []string
	}{
		{
			name:   "projects whose plan.paths match the changed files",
			files:  []string{"infra/prod/main.tf", "infra/staging/main.tf"},
			expect: []string{"prod", "staging"},
		},
		{
			name:   "plan.paths pointing outside dir",
			files:  []string{"infra/modules/vpc/main.tf"},
			expect: []string{"prod"},
		},
		{
			name:   "no project matches",
			files:  []string{"README.md"},
			expect: []string{},
		},
		{
			name:    "a project named with -p is found even if it is not changed",
			project: "dev",
			files:   []string{"infra/prod/main.tf"},
			expect:  []string{"dev"},
		},
		{
			name:    "unknown project",
			project: "unknown",
			files:   []string{"infra/prod/main.tf"},
			expect:  []string{},
		},
		{
			name:      "-w narrows the changed projects to the workspace",
			workspace: "staging",
			files:     []string{"infra/prod/main.tf", "infra/staging/main.tf", "infra/dev/main.tf"},
			expect:    []string{"staging"},
		},
		{
			name:      "-w default matches projects without workspace",
			workspace: "default",
			files:     []string{"infra/prod/main.tf", "infra/staging/main.tf"},
			expect:    []string{"prod"},
		},
		{
			name:      "-p and -w that match",
			project:   "staging",
			workspace: "staging",
			expect:    []string{"staging"},
		},
		{
			name:      "-p and -w that do not match",
			project:   "staging",
			workspace: "dev",
			expect:    []string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			projects := (&App{}).findProjectConfigs(cfg, tt.project, tt.workspace, tt.files)
			names := make([]string, 0, len(projects))
			for _, p := range projects {
				names = append(names, p.Name)
			}
			assert.Equal(t, tt.expect, names)
		})
	}
}

// Terraform cannot select a workspace in a configured backend before init.
func TestApp_selectsWorkspaceAfterInit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	project := &config.Project{Name: "test", Workspace: "staging", Plan: &config.Plan{Paths: []string{"**"}}}
	tests := []struct {
		name string
		run  func(app *App) error
	}{
		{
			name: "plan",
			run: func(app *App) error {
				_, err := app.tfPlan(ctx, 1, "test-sha", project, &command.Plan{})
				return err
			},
		},
		{
			name: "apply",
			run: func(app *App) error {
				applied := *project
				applied.Dir = t.TempDir()
				applied.Apply = &config.Apply{RequireUndiverged: new(false)}
				pr := &github.PullRequest{Number: 1, HeadSHA: "test-sha"}
				_, err := app.tfApply(ctx, pr, &applied, &github.Artifact{ID: 1}, nil)
				return err
			},
		},
		{
			name: "import",
			run: func(app *App) error {
				return app.tfImport(ctx, 1, project, &command.Import{})
			},
		},
		{
			name: "state rm",
			run: func(app *App) error {
				return app.tfStateRm(ctx, 1, project, &command.StateRm{})
			},
		},
		{
			name: "force unlock",
			run: func(app *App) error {
				return app.tfForceUnlock(ctx, 1, project, &command.Unlock{})
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app, m := newTestAppAndMock(gomock.NewController(t))
			m.github.EXPECT().CreateCommitStatus(ctx, gomock.Any()).Return(nil).AnyTimes()
			m.github.EXPECT().FindPullRequestByLabel(ctx, gomock.Any()).Return(&github.PullRequest{Number: 1}, nil).AnyTimes()
			m.github.EXPECT().DownloadArtifact(ctx, gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			m.archive.EXPECT().Decompress(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			m.terraform.EXPECT().Setup(ctx).Return(nil)
			m.terraform.EXPECT().CompareVersion(ctx, "").Return(nil)
			gomock.InOrder(
				m.terraform.EXPECT().Init(ctx, gomock.Any(), gomock.Any()).Return(&terraform.Output{}, nil),
				// The error ends the command here.
				m.terraform.EXPECT().SwitchWorkspace(ctx, "staging").Return(assert.AnError),
			)
			require.ErrorIs(t, tt.run(app), assert.AnError)
		})
	}
}

// newTestProjects returns a config with three projects, and a file of each of them.
func newTestProjects(t *testing.T) (*config.Config, []string) {
	cfg := &config.Config{}
	var files []string
	for _, name := range []string{"prod", "staging", "dev"} {
		dir := t.TempDir()
		cfg.Projects = append(cfg.Projects, &config.Project{
			Name: name, Dir: dir, Plan: &config.Plan{Paths: []string{"*.tf"}, Auto: true},
		})
		files = append(files, filepath.Join(dir, "main.tf"))
	}
	return cfg, files
}

// expectTerraformSetup expects what mu does before and after it plans or applies any number of projects.
func expectTerraformSetup(ctx context.Context, m *mock, files []string) {
	m.github.EXPECT().CreateLabel(ctx, "mu_in_progress_1", gomock.Any(), "").Return(nil)
	m.github.EXPECT().AddPullRequestLabels(ctx, 1, []string{"mu_in_progress_1"}).Return(nil)
	m.github.EXPECT().DeleteLabel(notCancelled, "mu_in_progress_1").Return(nil)
	m.github.EXPECT().ListFiles(ctx, 1).Return(files, nil)
	m.github.EXPECT().CreateCommitStatus(ctx, gomock.Any()).Return(nil).AnyTimes()
	m.github.EXPECT().FindPullRequestByLabel(ctx, gomock.Any()).Return(&github.PullRequest{Number: 1}, nil).AnyTimes()
	m.github.EXPECT().ListPullRequestComments(ctx, 1).Return(nil, nil).AnyTimes()
	m.terraform.EXPECT().Setup(ctx).Return(nil).AnyTimes()
	m.terraform.EXPECT().CompareVersion(ctx, "").Return(nil).AnyTimes()
	m.terraform.EXPECT().Init(ctx, gomock.Any(), gomock.Any()).Return(&terraform.Output{}, nil).AnyTimes()
	m.terraform.EXPECT().SwitchWorkspace(ctx, "").Return(nil).AnyTimes()
}

func TestApp_planProjects(t *testing.T) {
	artifactName := func(project string) string { return "mu_" + project + "__1_" + testCommits[0] }
	run := map[string]func(ctx context.Context, app *App, cfg *config.Config) error{
		"auto plan": func(ctx context.Context, app *App, cfg *config.Config) error {
			return app.executeTerraformAutoPlan(ctx, 1, testCommits[0], cfg)
		},
		"mu plan": func(ctx context.Context, app *App, cfg *config.Config) error {
			return app.executeTerraformPlan(ctx, 1, testCommits[0], cfg, &command.Plan{})
		},
	}
	tests := []struct {
		name string
		// failed are the projects whose plan fails.
		failed []string
		// cancelled is the project during whose plan the run is cancelled.
		cancelled string
		planned   []string
		uploaded  []string
	}{
		{
			name:     "every plan is uploaded",
			planned:  []string{"prod", "staging", "dev"},
			uploaded: []string{"prod", "staging", "dev"},
		},
		{
			name:     "the plans of the others are uploaded when one fails",
			failed:   []string{"prod"},
			planned:  []string{"prod", "staging", "dev"},
			uploaded: []string{"staging", "dev"},
		},
		{
			name:    "nothing is uploaded when every plan fails",
			failed:  []string{"prod", "staging", "dev"},
			planned: []string{"prod", "staging", "dev"},
		},
		{
			name:      "no other project is planned after the run is cancelled",
			cancelled: "staging",
			planned:   []string{"prod", "staging"},
			uploaded:  []string{"prod"},
		},
	}
	for entry, runPlan := range run {
		for _, tt := range tests {
			t.Run(entry+"/"+tt.name, func(t *testing.T) {
				outputPath := filepath.Join(t.TempDir(), "output")
				t.Setenv("GITHUB_OUTPUT", outputPath)
				app, m := newTestAppAndMock(gomock.NewController(t))
				app.uploadArtifactDir = filepath.Join(t.TempDir(), "upload")
				cfg, files := newTestProjects(t)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()

				expectTerraformSetup(ctx, m, files)
				m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Any()).Return(nil).AnyTimes()
				// Earlier plans of this commit are deleted before anything is planned.
				deleted := m.github.EXPECT().DeleteArtifactsByNames(ctx, []string{
					artifactName("prod"), artifactName("staging"), artifactName("dev"),
				}).Return(nil)
				var planned []string
				m.terraform.EXPECT().Plan(ctx, gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, params *terraform.PlanParams, _ ...terraform.Option) (*terraform.Output, error) {
						project := strings.TrimSuffix(params.Out, "__1.tfplan")
						planned = append(planned, project)
						if project == tt.cancelled {
							cancel()
							return nil, ctx.Err()
						}
						return &terraform.Output{HasError: slices.Contains(tt.failed, project)}, nil
					}).After(deleted).AnyTimes()

				err := runPlan(ctx, app, cfg)
				for _, project := range tt.failed {
					require.ErrorIs(t, err, errPlanFailed)
					require.ErrorContains(t, err, project+": ")
				}
				if tt.cancelled != "" {
					require.ErrorIs(t, err, context.Canceled)
				}
				if len(tt.failed) == 0 && tt.cancelled == "" {
					require.NoError(t, err)
				}
				assert.Equal(t, tt.planned, planned)

				if len(tt.uploaded) == 0 {
					assert.NoFileExists(t, outputPath)
					assert.NoDirExists(t, app.uploadArtifactDir)
					return
				}
				output, err := os.ReadFile(outputPath)
				require.NoError(t, err)
				assert.Contains(t, string(output), "upload_artifact")
				file, err := os.ReadFile(filepath.Join(app.uploadArtifactDir, "action.yaml"))
				require.NoError(t, err)
				for _, project := range cfg.Projects {
					if slices.Contains(tt.uploaded, project.Name) {
						assert.Contains(t, string(file), "name: "+artifactName(project.Name)+"\n")
						// The plan file and what mu apply has to know about it.
						path := filepath.Join(project.Dir, project.Name+"__1.tfplan")
						assert.Contains(t, string(file), "path: |-\n          "+path+"\n          "+path+".json\n")
						assert.FileExists(t, path+".json")
						assert.Contains(t, string(output), `"name":"`+project.Name+`"`)
					} else {
						assert.NotContains(t, string(file), artifactName(project.Name))
						assert.NotContains(t, string(output), `"name":"`+project.Name+`"`)
					}
				}
			})
		}
	}
}

// savedPlans are the names of artifacts in the repository.
type savedPlans []string

func (s savedPlans) get(_ context.Context, names []string) (github.Artifacts, error) {
	artifacts := github.Artifacts{}
	for i, name := range s {
		if slices.Contains(names, name) {
			artifacts[name] = &github.Artifact{ID: int64(i + 1), Name: name}
		}
	}
	return artifacts, nil
}

func (s *savedPlans) delete(_ context.Context, match func(string) bool) error {
	*s = slices.DeleteFunc(*s, match)
	return nil
}

func TestApp_executeTerraformApply_savedPlans(t *testing.T) {
	t.Parallel()
	artifactName := func(project string, commit int) string { return "mu_" + project + "__1_" + testCommits[commit] }
	tests := []struct {
		name string
		// saved are the plans in the repository, and left those that are left after mu apply.
		saved, left savedPlans
		// failed is the project whose apply fails.
		failed  string
		applied []string
		comment string
		err     error
	}{
		{
			name:    "plans of an earlier commit are not applied",
			saved:   savedPlans{artifactName("prod", 0), artifactName("staging", 0), artifactName("dev", 0)},
			left:    savedPlans{artifactName("prod", 0), artifactName("staging", 0), artifactName("dev", 0)},
			comment: "There is no saved plan of the latest commit (" + testCommits[1] + ") for the `prod` project.",
			err:     errNotFoundPlanFile,
		},
		{
			name:    "a plan saved by mu v0.0.12 is not applied, since its commit is unknown",
			saved:   savedPlans{"mu_prod__1"},
			left:    savedPlans{"mu_prod__1"},
			comment: "There is no saved plan of the latest commit",
			err:     errNotFoundPlanFile,
		},
		{
			name: "the plans of every commit are deleted after the apply",
			saved: savedPlans{
				artifactName("prod", 0), artifactName("prod", 1), artifactName("staging", 1), artifactName("dev", 1),
				"mu_prod__2_" + testCommits[1],
			},
			left:    savedPlans{"mu_prod__2_" + testCommits[1]},
			applied: []string{"prod", "staging", "dev"},
		},
		{
			name:    "projects without a plan of the latest commit are skipped",
			saved:   savedPlans{artifactName("prod", 0), artifactName("staging", 1)},
			left:    savedPlans{artifactName("prod", 0)},
			applied: []string{"staging"},
			comment: "Skipped `prod`, `dev`: there is no saved plan of the latest commit (" + testCommits[1] + ").",
		},
		{
			name:    "only the plans that were applied are deleted when an apply fails",
			saved:   savedPlans{artifactName("prod", 1), artifactName("staging", 1), artifactName("dev", 1)},
			left:    savedPlans{artifactName("staging", 1), artifactName("dev", 1)},
			failed:  "staging",
			applied: []string{"prod", "staging"},
			err:     errApplyFailed,
		},
		{
			name:    "no plan is deleted when the first apply fails",
			saved:   savedPlans{artifactName("prod", 1), artifactName("staging", 1), artifactName("dev", 1)},
			left:    savedPlans{artifactName("prod", 1), artifactName("staging", 1), artifactName("dev", 1)},
			failed:  "prod",
			applied: []string{"prod"},
			err:     errApplyFailed,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app, m := newTestAppAndMock(gomock.NewController(t))
			cfg, files := newTestProjects(t)
			for _, project := range cfg.Projects {
				project.Apply = &config.Apply{RequireUndiverged: new(false)}
			}
			ctx := context.Background()
			saved := slices.Clone(tt.saved)

			expectTerraformSetup(ctx, m, files)
			m.github.EXPECT().ListReviews(ctx, 1).Return(nil, nil)
			m.github.EXPECT().MultiGetArtifactsByNames(ctx, gomock.Any()).DoAndReturn(saved.get)
			m.github.EXPECT().DeleteArtifacts(ctx, gomock.Any()).DoAndReturn(saved.delete).AnyTimes()
			m.github.EXPECT().DownloadArtifact(ctx, gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			m.archive.EXPECT().Decompress(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			var comments, applied []string
			m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Any()).DoAndReturn(
				func(_ context.Context, _ int, body string) error {
					comments = append(comments, body)
					return nil
				}).AnyTimes()
			m.terraform.EXPECT().Apply(ctx, gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, params *terraform.ApplyParams, _ ...terraform.Option) (*terraform.Output, error) {
					project := strings.TrimSuffix(params.PlanFilePath, "__1.tfplan")
					applied = append(applied, project)
					return &terraform.Output{HasError: project == tt.failed}, nil
				}).AnyTimes()

			pr := newTestPullRequest("clean")
			pr.HeadSHA = testCommits[1]
			err := app.executeTerraformApply(ctx, pr, cfg, &command.Apply{})
			require.ErrorIs(t, err, tt.err)
			if tt.failed != "" {
				require.ErrorContains(t, err, tt.failed+": ")
			}
			assert.Equal(t, tt.applied, applied)
			assert.Equal(t, tt.left, saved)
			if tt.comment != "" {
				require.NotEmpty(t, comments)
				assert.Contains(t, comments[0], tt.comment)
				assert.True(t, strings.HasPrefix(comments[0], muPlanMeta), "the next plan hides the comment")
			}
			if !strings.HasPrefix(tt.comment, "Skipped") {
				assert.NotContains(t, strings.Join(comments, "\n"), "Skipped")
			}
		})
	}
}

func TestApp_executeTerraformImport_savedPlans(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		saved, left savedPlans
		err         error
	}{
		{
			name:  "a plan of an earlier commit does not count",
			saved: savedPlans{"mu_prod__1_" + testCommits[0]},
			left:  savedPlans{"mu_prod__1_" + testCommits[0]},
			err:   errNotFoundPlanFile,
		},
		{
			name:  "the plans of every commit are deleted after the import",
			saved: savedPlans{"mu_prod__1_" + testCommits[0], "mu_prod__1_" + testCommits[1], "mu_dev__1_" + testCommits[1]},
			left:  savedPlans{"mu_dev__1_" + testCommits[1]},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app, m := newTestAppAndMock(gomock.NewController(t))
			cfg, files := newTestProjects(t)
			ctx := context.Background()
			saved := slices.Clone(tt.saved)

			expectTerraformSetup(ctx, m, files)
			m.github.EXPECT().MultiGetArtifactsByNames(ctx, gomock.Any()).DoAndReturn(saved.get)
			m.github.EXPECT().CreateIssueComment(ctx, 1, gomock.Any()).Return(nil).AnyTimes()
			if tt.err == nil {
				m.terraform.EXPECT().Import(ctx, gomock.Any(), gomock.Any()).Return(&terraform.ImportOutput{}, nil)
				m.github.EXPECT().DeleteArtifacts(ctx, gomock.Any()).DoAndReturn(saved.delete)
			}

			err := app.executeTerraformImport(ctx, 1, testCommits[1], cfg, &command.Import{Project: "prod"})
			require.ErrorIs(t, err, tt.err)
			assert.Equal(t, tt.left, saved)
		})
	}
}
