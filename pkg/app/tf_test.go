package app

import (
	"context"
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
			expect:       "mu_test_default_1",
			expectPlanFn: "test_default_1.tfplan",
		},
		{
			name:         "empty workspace",
			project:      "test",
			workspace:    "",
			expect:       "mu_test__1",
			expectPlanFn: "test__1.tfplan",
		},
		{
			name:         "slash in the project name",
			project:      "aws/prod",
			workspace:    "default",
			expect:       "mu_aws%2Fprod_default_1",
			expectPlanFn: "aws%2Fprod_default_1.tfplan",
		},
		{
			name:         "slash in the workspace",
			project:      "test",
			workspace:    "team/a",
			expect:       "mu_test_team%2Fa_1",
			expectPlanFn: "test_team%2Fa_1.tfplan",
		},
		{
			name:         "every rejected character",
			project:      "a\":<>|*?\r\n\\/b",
			workspace:    "default",
			expect:       "mu_a%22%3A%3C%3E%7C%2A%3F%0D%0A%5C%2Fb_default_1",
			expectPlanFn: "a%22%3A%3C%3E%7C%2A%3F%0D%0A%5C%2Fb_default_1.tfplan",
		},
		{
			name:         "percent sign is escaped so that names stay distinct",
			project:      "a%2Fb",
			workspace:    "default",
			expect:       "mu_a%252Fb_default_1",
			expectPlanFn: "a%252Fb_default_1.tfplan",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app := &App{}
			artifactName := app.genArtifactName(tt.project, tt.workspace, 1)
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
		assert.NotEqual(t, app.genArtifactName("a/b", "default", 1), app.genArtifactName("a%2Fb", "default", 1))
	})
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
				_, err := app.tfApply(ctx, 1, "test-sha", &applied, &github.Artifact{ID: 1}, nil)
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
