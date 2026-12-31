package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfig_Validate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		cfg    *Config
		expect error
	}{
		{
			name: "success",
			cfg: &Config{
				Version: 1,
				Projects: []*Project{
					{
						Name:      "test",
						Dir:       ".",
						Workspace: "default",
						Terraform: &Terraform{
							Version: "latest",
						},
						Plan: &Plan{
							Paths: []string{
								"*tf*",
							},
							Auto: true,
						},
						Apply: &Apply{
							RequireApprovals: 1,
						},
					},
				},
			},
		},
		{
			name: "invalid version",
			cfg: &Config{
				Version: 0,
				Projects: []*Project{
					{
						Name:      "test",
						Dir:       ".",
						Workspace: "default",
						Terraform: &Terraform{
							Version: "latest",
						},
						Plan: &Plan{
							Paths: []string{
								"*tf*",
							},
							Auto: true,
						},
						Apply: &Apply{
							RequireApprovals: 1,
						},
					},
				},
			},
			expect: ErrInvalidConfig,
		},
		{
			name: "invalid projects",
			cfg: &Config{
				Version:  0,
				Projects: []*Project{},
			},
			expect: ErrInvalidConfig,
		},
		{
			name: "invalid project.name",
			cfg: &Config{
				Version: 1,
				Projects: []*Project{
					{
						Name:      "",
						Dir:       ".",
						Workspace: "default",
						Terraform: &Terraform{
							Version: "latest",
						},
						Plan: &Plan{
							Paths: []string{
								"*tf*",
							},
							Auto: true,
						},
						Apply: &Apply{
							RequireApprovals: 1,
						},
					},
				},
			},
			expect: ErrInvalidConfig,
		},
		{
			name: "invalid project.dir",
			cfg: &Config{
				Version: 1,
				Projects: []*Project{
					{
						Name:      "test",
						Dir:       "",
						Workspace: "default",
						Terraform: &Terraform{
							Version: "latest",
						},
						Plan: &Plan{
							Paths: []string{
								"*tf*",
							},
							Auto: true,
						},
						Apply: &Apply{
							RequireApprovals: 1,
						},
					},
				},
			},
			expect: ErrInvalidConfig,
		},
		{
			name: "invalid project.plan.paths",
			cfg: &Config{
				Version: 1,
				Projects: []*Project{
					{
						Name:      "test",
						Dir:       ".",
						Workspace: "default",
						Terraform: &Terraform{
							Version: "latest",
						},
						Plan: &Plan{
							Paths: []string{},
							Auto:  true,
						},
						Apply: &Apply{
							RequireApprovals: 1,
						},
					},
				},
			},
			expect: ErrInvalidConfig,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := tt.cfg.Validate()
			if tt.expect != nil {
				require.Error(t, err)
				assert.ErrorIs(t, err, tt.expect)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestProject_HasModifiedFiles(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		dir    string
		files  []string
		expect bool
	}{
		{
			name:   "file in project dir",
			dir:    "test/aws",
			files:  []string{"test/aws/main.tf"},
			expect: true,
		},
		{
			name:   "file in subdirectory",
			dir:    "test/aws",
			files:  []string{"test/aws/modules/vpc/main.tf"},
			expect: true,
		},
		{
			name:   "sibling dir sharing the prefix",
			dir:    "test/aws",
			files:  []string{"test/aws-prod/main.tf"},
			expect: false,
		},
		{
			name:   "file in parent dir",
			dir:    "test/aws",
			files:  []string{"test/main.tf", "README.md"},
			expect: false,
		},
		{
			name:   "one of several files matches",
			dir:    "test/aws",
			files:  []string{"README.md", "test/aws/main.tf"},
			expect: true,
		},
		{
			name:   "dir not cleaned",
			dir:    "./test/aws/",
			files:  []string{"test/aws/main.tf"},
			expect: true,
		},
		{
			name:   "root dir: file at root",
			dir:    ".",
			files:  []string{"main.tf"},
			expect: true,
		},
		{
			name:   "root dir: file in subdirectory",
			dir:    ".",
			files:  []string{"modules/vpc/main.tf"},
			expect: true,
		},
		{
			name:   "no modified files",
			dir:    ".",
			files:  nil,
			expect: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := &Project{Dir: tt.dir}
			assert.Equal(t, tt.expect, p.HasModifiedFiles(tt.files))
		})
	}
}

func TestProject_IsChangedBy(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		paths  []string
		files  []string
		expect bool
	}{
		{
			name:   "file matches plan.paths in dir",
			paths:  []string{"*.tf"},
			files:  []string{"infra/prod/main.tf"},
			expect: true,
		},
		{
			name:   "file matches plan.paths outside dir",
			paths:  []string{"*.tf", "../modules/**"},
			files:  []string{"infra/modules/vpc/main.tf"},
			expect: true,
		},
		{
			name:   "file in dir that plan.paths does not match",
			paths:  []string{"*.tf"},
			files:  []string{"infra/prod/sub/main.tf"},
			expect: true,
		},
		{
			name:   "file outside dir that plan.paths does not match",
			paths:  []string{"*.tf"},
			files:  []string{"infra/staging/main.tf", "README.md"},
			expect: false,
		},
		{
			name:   "no modified files",
			paths:  []string{"**"},
			files:  nil,
			expect: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := &Project{Dir: "infra/prod", Plan: &Plan{Paths: tt.paths}}
			assert.Equal(t, tt.expect, p.IsChangedBy(tt.files))
		})
	}
}

func TestProject_InWorkspace(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		project   string
		workspace string
		expect    bool
	}{
		{name: "same workspace", project: "staging", workspace: "staging", expect: true},
		{name: "different workspace", project: "staging", workspace: "production", expect: false},
		{name: "default matches a project without workspace", project: "", workspace: "default", expect: true},
		{name: "default matches a project in default", project: "default", workspace: "default", expect: true},
		{name: "empty matches a project in default", project: "default", workspace: "", expect: true},
		{name: "default does not match another workspace", project: "staging", workspace: "default", expect: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := &Project{Workspace: tt.project}
			assert.Equal(t, tt.expect, p.InWorkspace(tt.workspace))
		})
	}
}

func TestPlan_HasMatchedPaths(t *testing.T) {
	t.Parallel()
	type args struct {
		paths   []string
		baseDir string
		files   []string
	}
	tests := []struct {
		name   string
		args   args
		expect bool
	}{
		{
			name: "success",
			args: args{
				paths: []string{
					"*.tf*",
				},
				baseDir: "",
				files: []string{
					"main.tf",
				},
			},
			expect: true,
		},
		{
			name: "ignore setting",
			args: args{
				paths: []string{
					"!*.tf*",
				},
				baseDir: "",
				files: []string{
					"main.tf",
				},
			},
			expect: false,
		},
		{
			name: "unmatched files",
			args: args{
				paths: []string{
					"*.tf*",
				},
				baseDir: "",
				files: []string{
					"main",
				},
			},
			expect: false,
		},
		{
			name: "success: modules",
			args: args{
				paths: []string{
					"modules/**",
				},
				baseDir: "test",
				files: []string{
					"test/modules/hoge/main.tf",
				},
			},
			expect: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &Plan{
				Paths: tt.args.paths,
			}
			flag := cfg.HasMatchedPaths(tt.args.baseDir, tt.args.files)
			assert.Equal(t, tt.expect, flag)
		})
	}
}

func TestLoad(t *testing.T) {
	t.Setenv("TERRAFORM_VERSION", "1.9.3")
	cfg, err := Load("./testdata/mu.yaml", WithDefaultTerraformVersion("1.9.0"))
	require.NoError(t, err)
	expect := &Config{
		defaultTerraformVersion: "1.9.0",
		Version:                 1,
		Projects: Projects{
			{
				Name:      "test",
				Dir:       "test/aws",
				Workspace: "default",
				Terraform: &Terraform{
					Version:  "1.9.3",
					ExecPath: "",
					Vars: []string{
						"key=value",
					},
					VarFiles:          []string{"test.tfvar"},
					BackendConfigPath: "/path/to/backend.conf",
				},
				Plan: &Plan{
					Paths: []string{
						"*.tf*",
					},
					Auto: true,
				},
				Apply: &Apply{
					RequireApprovals: 1,
				},
				LockLabelColor: "",
			},
			{
				Name:      "sample",
				Dir:       "test/sample",
				Workspace: "",
				Terraform: &Terraform{
					Version:  "1.9.0",
					ExecPath: "",
					Vars:     nil,
					VarFiles: nil,
					BackendConfig: map[string]string{
						"bucket": "test-bucket",
						"prefix": "test/state",
					},
				},
				Plan: &Plan{
					Paths: []string{
						"*.tf*",
					},
					Auto: true,
				},
				Apply:          nil,
				LockLabelColor: "",
			},
		},
	}
	assert.Equal(t, expect, cfg)
}

func TestLoad_Validate_mistakes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		config string
		// expect is a part of the error message, or "" when the config is valid.
		expect string
	}{
		{
			name: "valid",
			config: `version: 1
projects:
  - &base
    name: a
    dir: a
    plan: {auto: true, paths: ["**", "!**/*.md", "../modules/[a-z]*/**"]}
  - <<: *base
    name: b
`,
		},
		{
			name: "mistyped key",
			config: `version: 1
projects:
  - name: a
    dir: a
    plan: {paths: ["**"]}
    apply:
      require_approval: 2
`,
			expect: "line 7: field require_approval not found",
		},
		{
			name: "dir is missing",
			config: `version: 1
projects:
  - name: a
    plan: {paths: ["**"]}
`,
			expect: "Projects[0].Dir",
		},
		{
			name: "duplicate names",
			config: `version: 1
projects:
  - {name: a, dir: a, plan: {paths: ["**"]}}
  - {name: a, dir: b, workspace: dev, plan: {paths: ["**"]}}
`,
			expect: `duplicate project name "a"`,
		},
		{
			name: "invalid pattern",
			config: `version: 1
projects:
  - {name: a, dir: a, plan: {paths: ["**", "*.t[f"]}}
`,
			expect: `project "a": invalid plan.paths pattern "*.t[f"`,
		},
		{
			name: "invalid pattern in an exclusion",
			config: `version: 1
projects:
  - {name: a, dir: a, plan: {paths: ["**", "![z-a].md"]}}
`,
			expect: `project "a": invalid plan.paths pattern "![z-a].md"`,
		},
		{
			name: "empty list item",
			config: `version: 1
projects:
  -
`,
			expect: "Projects[0]",
		},
		{
			name:   "empty file",
			config: "",
			expect: "Version",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "mu.yaml")
			require.NoError(t, os.WriteFile(path, []byte(tt.config), 0o600))
			cfg, err := Load(path)
			if err == nil {
				err = cfg.Validate()
			}
			if tt.expect == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrInvalidConfig)
			require.ErrorContains(t, err, tt.expect)
		})
	}
}

func TestConfig_Validate_terraformVersion(t *testing.T) {
	t.Parallel()
	const project = `version: 1
projects:
  - {name: a, dir: a, plan: {paths: ["**"]}, terraform: {version: "%s"}}
`
	tests := map[string]bool{
		"":             true,
		"latest":       true,
		"Latest":       true,
		"1.9.8":        true,
		"1.10.0-beta1": true,
		"1.9.8+ent":    true,
		// Ranges are not supported.
		"~> 1.9":   false,
		">= 1.9.0": false,
		"1.9.x":    false,
		// These never match the output of terraform version, which has 1.9.0 and 1.9.8.
		"1.9":    false,
		"v1.9.8": false,
		"stable": false,
	}
	for version, valid := range tests {
		// The version of a project and the input default_terraform_version take the same path.
		inputs := map[string]func() (*Config, error){
			"terraform.version": func() (*Config, error) {
				return Parse(fmt.Appendf(nil, project, version), WithDefaultTerraformVersion("1.0.0"))
			},
			"default_terraform_version": func() (*Config, error) {
				return Parse(fmt.Appendf(nil, project, ""), WithDefaultTerraformVersion(version))
			},
		}
		for input, parse := range inputs {
			t.Run(fmt.Sprintf("%s %q", input, version), func(t *testing.T) {
				t.Parallel()
				cfg, err := parse()
				require.NoError(t, err)
				err = cfg.Validate()
				if valid {
					require.NoError(t, err)
					return
				}
				require.ErrorIs(t, err, ErrInvalidConfig)
				require.ErrorContains(t, err, fmt.Sprintf(`project "a": invalid Terraform version %q`, version))
				require.ErrorContains(t, err, input)
			})
		}
	}
}

// The README recommends this pattern, since neither of the usual ones matches the lock file.
func TestPlan_HasMatchedPaths_lockFile(t *testing.T) {
	t.Parallel()
	files := []string{"infra/prod/.terraform.lock.hcl"}
	assert.False(t, (&Plan{Paths: []string{"**/*.tf", "*.tf*"}}).HasMatchedPaths("infra/prod", files))
	assert.True(t, (&Plan{Paths: []string{"**/*.tf", ".terraform.lock.hcl"}}).HasMatchedPaths("infra/prod", files))
}

func TestConfig_UseApplyOf(t *testing.T) {
	t.Parallel()
	// approvals of 0 stand for a project without apply.
	project := func(name, dir, workspace string, approvals int) *Project {
		p := &Project{Name: name, Dir: dir, Workspace: workspace}
		if approvals != 0 {
			p.Apply = &Apply{RequireApprovals: approvals}
		}
		return p
	}
	trusted := []*Project{
		project("prod", "infra/prod", "", 2),
		project("staging", "infra/staging", "staging", 1),
		project("dev", "infra/dev", "", 0),
	}
	tests := []struct {
		name    string
		trusted []*Project
		// project is the one of the pull request.
		project *Project
		expect  int
	}{
		{name: "lowered", trusted: trusted, project: project("prod", "infra/prod", "", 1), expect: 2},
		{name: "removed", trusted: trusted, project: project("prod", "infra/prod", "", 0), expect: 2},
		{name: "raised", trusted: trusted, project: project("staging", "infra/staging", "staging", 5), expect: 1},
		{name: "added to a project without conditions", trusted: trusted, project: project("dev", "infra/dev", "", 1), expect: 0},
		{name: "default is the empty workspace", trusted: trusted, project: project("dev", "infra/dev", "default", 0), expect: 0},
		{name: "renamed", trusted: trusted, project: project("production", "infra/prod", "", 0), expect: 2},
		{name: "a project without conditions moves to another dir", trusted: trusted, project: project("dev", "infra/prod", "", 0), expect: 2},
		{name: "another workspace", trusted: trusted, project: project("dev", "infra/dev", "prod", 0), expect: 2},
		{name: "a new project", trusted: trusted, project: project("new", "infra/new", "", 0), expect: 2},
		{name: "a new project with stricter conditions", trusted: trusted, project: project("new", "infra/new", "", 3), expect: 3},
		{name: "a new project where nothing has conditions", trusted: trusted[2:], project: project("new", "infra/new", "", 0), expect: 0},
		{name: "no projects on the default branch", project: project("new", "infra/new", "", 1), expect: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &Config{Projects: []*Project{tt.project}}
			cfg.UseApplyOf(&Config{Projects: tt.trusted})
			assert.Equal(t, tt.expect, cfg.Projects[0].Apply.GetRequireApprovals())
		})
	}
}

// The conditions that are on by default follow the same rules.
func TestConfig_UseApplyOf_defaultConditions(t *testing.T) {
	t.Parallel()
	for key, get := range map[string]func(*Apply) bool{
		"require_mergeable":  (*Apply).GetRequireMergeable,
		"require_undiverged": (*Apply).GetRequireUndiverged,
	} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			testUseApplyOfDefaultCondition(t, key, get)
		})
	}
}

func testUseApplyOfDefaultCondition(t *testing.T, key string, get func(*Apply) bool) {
	t.Helper()
	const project = `
  - name: %s
    dir: infra/%s
    plan: {paths: ["*.tf"]}
`
	notRequired := "    apply: {" + key + ": false}\n"
	parse := func(t *testing.T, projects ...string) *Config {
		t.Helper()
		cfg, err := Parse([]byte("version: 1\nprojects:" + strings.Join(projects, "")))
		require.NoError(t, err)
		require.NoError(t, cfg.Validate())
		return cfg
	}
	prod, dev := fmt.Sprintf(project, "prod", "prod"), fmt.Sprintf(project, "dev", "dev")
	tests := []struct {
		name string
		// checkedOut has the project of the pull request, and trusted those of the default branch.
		checkedOut, trusted *Config
		expect              bool
	}{
		{name: "required by default", checkedOut: parse(t, dev), trusted: parse(t, dev), expect: true},
		{name: "the pull request turns it off", checkedOut: parse(t, dev+notRequired), trusted: parse(t, dev), expect: true},
		{name: "turned off on the default branch", checkedOut: parse(t, dev), trusted: parse(t, dev+notRequired), expect: false},
		{
			name:       "a new project, required by another one",
			checkedOut: parse(t, dev+notRequired), trusted: parse(t, prod), expect: true,
		},
		{
			name:       "a new project, required by none",
			checkedOut: parse(t, dev+notRequired), trusted: parse(t, prod+notRequired), expect: false,
		},
		{
			name:       "a new project that requires it itself",
			checkedOut: parse(t, dev), trusted: parse(t, prod+notRequired), expect: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.checkedOut.UseApplyOf(tt.trusted)
			assert.Equal(t, tt.expect, get(tt.checkedOut.Projects[0].Apply))
		})
	}
}
