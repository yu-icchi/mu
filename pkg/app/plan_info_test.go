package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yu-icchi/mu/pkg/command"
	"github.com/yu-icchi/mu/pkg/config"
	"github.com/yu-icchi/mu/pkg/github"
)

// mergedBase is the commit of the base branch in the merge commit that newTestRepo checks out.
var mergedBase = strings.Repeat("c3", 20)

// checkedOutCommit returns the commit that newTestRepo checked out in repoDir.
func checkedOutCommit(t *testing.T, repoDir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoDir, ".git", "HEAD"))
	require.NoError(t, err)
	return strings.TrimSpace(string(data))
}

func TestApp_checkPlanOfBase(t *testing.T) {
	const planAgain = "Please run `mu plan` again."
	files := func(names ...string) func(dir string) []string {
		return func(dir string) []string {
			paths := make([]string, 0, len(names))
			for _, name := range names {
				paths = append(paths, filepath.Join(dir, name))
			}
			return paths
		}
	}
	tests := []struct {
		name string
		// files are those that the base branch changed since the plan, for the dir of the project.
		files func(dir string) []string
		// rewritten is whether the base branch does not have the commit anymore, and truncated whether GitHub
		// does not list all files.
		rewritten, truncated bool
		err                  error
		// head is whether the head was planned without merging the base branch, and noGit whether mu could not
		// find out what was planned.
		head, noGit bool
		// info replaces the information in the artifact.
		info        *string
		notRequired bool

		// compared is the commit that the base branch is compared with.
		compared  string
		comment   []string
		expectErr error
	}{
		{name: "no new commits on the base branch", compared: mergedBase},
		{name: "other files changed", files: files("../other/main.tf", "README.md"), compared: mergedBase},
		{
			name: "the project changed", files: files("../other/main.tf", "main.tf", "vars.tf"), compared: mergedBase,
			comment: []string{
				"\n:x: The saved plan of the `prod` project was not applied, because `release` has changed the project since:\n\n- `",
				"/main.tf`\n- `", "/vars.tf`\n\n" + planAgain,
			},
			expectErr: errOutdatedPlan,
		},
		{
			name:     "many files of the project changed",
			files:    files("1.tf", "2.tf", "3.tf", "4.tf", "5.tf", "6.tf", "7.tf", "8.tf", "9.tf", "10.tf", "11.tf", "12.tf"),
			compared: mergedBase, comment: []string{"/10.tf`\n- and 2 more\n\n" + planAgain}, expectErr: errOutdatedPlan,
		},
		{name: "the condition is off", files: files("main.tf"), notRequired: true},
		{
			name: "a force push removed the commit", rewritten: true, compared: mergedBase,
			comment:   []string{"the commit of the base branch that it was made with (" + mergedBase + ") is not on `release`. " + planAgain},
			expectErr: errOutdatedPlan,
		},
		{
			name: "GitHub does not know the commit anymore", err: github.ErrNotFound, compared: mergedBase,
			comment: []string{"is not on `release`. " + planAgain}, expectErr: errOutdatedPlan,
		},
		{
			name: "GitHub does not list all files", files: files("../other/main.tf"), truncated: true, compared: mergedBase,
			comment: []string{"has changed so many files since", planAgain}, expectErr: errOutdatedPlan,
		},
		{name: "the changes cannot be read", err: assert.AnError, compared: mergedBase, expectErr: assert.AnError},
		{name: "planned without the base branch", head: true, rewritten: true, compared: "head"},
		{
			name: "planned without the base branch, which changed the project", head: true, rewritten: true,
			files: files("main.tf"), compared: "head",
			// Another plan of the same commit would not have the changes either.
			comment:   []string{"Please merge `release` into the pull request, or rebase it."},
			expectErr: errOutdatedPlan,
		},
		{name: "the commit was not found out", noGit: true, files: files("main.tf")},
		{
			name: "a plan of an earlier version of mu", info: new(""),
			comment: []string{"it does not tell which commit of `release` it was made with", planAgain}, expectErr: errOutdatedPlan,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newTestCommands(t)
			prod := r.cfg.Projects[0]
			if tt.notRequired {
				prod.Apply = &config.Apply{RequireUndiverged: new(false)}
			}
			if tt.head {
				r.pr.HeadSHA = checkedOutCommit(t, r.app.repoDir)
			}
			if tt.noGit {
				r.app.repoDir = t.TempDir()
			}
			require.NoError(t, r.plan("prod"))
			if tt.info != nil {
				delete(r.infos, prod.Dir)
			}
			r.comments = nil
			r.changes = &github.BranchChanges{HasCommit: !tt.rewritten, IsComplete: !tt.truncated}
			if tt.files != nil {
				r.changes.Files = tt.files(prod.Dir)
			}
			r.changesErr = tt.err

			err := r.apply("prod")
			require.ErrorIs(t, err, tt.expectErr)
			if tt.compared == "head" {
				tt.compared = r.pr.HeadSHA
			}
			assert.Equal(t, tt.compared, r.compared)
			if tt.expectErr == nil {
				assert.Equal(t, "success", r.applyStatuses()["prod"])
				assert.Empty(t, r.plans)
			} else {
				// Nothing was applied, and Terraform did not run.
				assert.Equal(t, "failure", r.applyStatuses()["prod"])
				assert.Equal(t, "pending: 0 of 3 projects applied.", r.applyStatuses()[""])
				assert.Len(t, r.plans, 1)
			}
			if tt.comment != nil {
				require.Len(t, r.comments, 1)
				assert.True(t, strings.HasPrefix(r.comments[0], muPlanMeta), "the next plan hides the comment")
				for _, part := range tt.comment {
					assert.Contains(t, r.comments[0], part)
				}
				if tt.head {
					assert.NotContains(t, r.comments[0], planAgain)
				}
			}
			entries, err := os.ReadDir(prod.Dir)
			require.NoError(t, err)
			assert.Empty(t, entries)

			// A new plan has the changes.
			if tt.expectErr != nil {
				r.changes, r.changesErr = &github.BranchChanges{HasCommit: true, IsComplete: true}, nil
				require.NoError(t, r.plan("prod"))
				require.NoError(t, r.apply("prod"))
			}
		})
	}
}

// The projects before the one whose plan is outdated are applied, as for any other failure.
func TestApp_checkPlanOfBase_oneProject(t *testing.T) {
	r := newTestCommands(t)
	require.NoError(t, r.autoPlan())
	r.changes.Files = []string{filepath.Join(r.cfg.Projects[1].Dir, "main.tf")}

	err := r.app.executeTerraformApply(context.Background(), r.pr, r.cfg, &command.Apply{})
	require.ErrorIs(t, err, errOutdatedPlan)
	assert.Equal(t, map[string]string{
		"prod": "success", "staging": "failure", "dev": "pending", "": "pending: 1 of 3 projects applied.",
	}, r.applyStatuses())
}

func TestReadPlanInfo(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "test.tfplan"+planInfoExt)
	_, err := readPlanInfo(path)
	require.ErrorIs(t, err, os.ErrNotExist)

	require.NoError(t, (&planInfo{BaseCommit: mergedBase}).write(path))
	info, err := readPlanInfo(path)
	require.NoError(t, err)
	assert.Equal(t, &planInfo{BaseCommit: mergedBase}, info)

	require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
	_, err = readPlanInfo(path)
	require.Error(t, err)
}
