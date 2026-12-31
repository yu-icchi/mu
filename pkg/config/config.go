package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/go-playground/validator/v10"
	"github.com/hashicorp/go-version"
	"github.com/moby/patternmatcher"
	"gopkg.in/yaml.v3"
)

var ErrInvalidConfig = errors.New("invalid config")

// latestVersion is the terraform.version that stands for the latest release of Terraform.
const latestVersion = "latest"

type Config struct {
	Version                 int        `yaml:"version" validate:"oneof=1"`
	Projects                []*Project `yaml:"projects" validate:"required,dive,required"`
	defaultTerraformVersion string
}

func (c *Config) GetProject(name string) *Project {
	if c == nil {
		return nil
	}
	for _, project := range c.Projects {
		if project.Name == name {
			return project
		}
	}
	return nil
}

// UseApplyOf replaces the apply conditions of the projects in c with those in trusted. c is the config
// of a pull request and trusted the one of the default branch, so that a pull request cannot change
// the conditions that it has to meet itself.
//
// A project is the same one in both only if its name, dir and workspace are. Otherwise a pull request
// could rename a project, or point one without conditions at the dir of another. The conditions of a
// project that trusted does not have are the strictest ones there, or its own if they are stricter.
func (c *Config) UseApplyOf(trusted *Config) {
	strictest := &Apply{RequireMergeable: new(false), RequireUndiverged: new(false)}
	for _, project := range trusted.Projects {
		strictest = strictest.stricter(project.Apply)
	}
	for _, project := range c.Projects {
		if same := trusted.GetProject(project.Name); same != nil &&
			same.Dir == project.Dir && same.InWorkspace(project.Workspace) {
			project.Apply = same.Apply
			continue
		}
		project.Apply = strictest.stricter(project.Apply)
	}
}

func (c *Config) Validate() error {
	validate := validator.New()
	err := validate.Struct(c)
	if err != nil {
		return fmt.Errorf("%w: %w", err, ErrInvalidConfig)
	}
	names := make(map[string]struct{}, len(c.Projects))
	for _, project := range c.Projects {
		// Locks, commit statuses and -p tell projects apart by name only.
		if _, ok := names[project.Name]; ok {
			return fmt.Errorf("duplicate project name %q: %w", project.Name, ErrInvalidConfig)
		}
		names[project.Name] = struct{}{}
		if err := project.Plan.validatePaths(project.Dir); err != nil {
			return fmt.Errorf("project %q: %w: %w", project.Name, err, ErrInvalidConfig)
		}
		if err := project.Terraform.validateVersion(); err != nil {
			return fmt.Errorf("project %q: %w", project.Name, err)
		}
	}
	return nil
}

func (c *Config) UnmarshalYAML(unmarshal func(any) error) error {
	type config Config
	if err := unmarshal((*config)(c)); err != nil {
		return err
	}
	for _, project := range c.Projects {
		if project == nil {
			// An empty list item. Validate reports it.
			continue
		}
		// path.Clean turns an empty dir into ".", which would hide from Validate that it is missing.
		if project.Dir != "" {
			project.Dir = path.Clean(project.Dir)
		}
		if project.Terraform == nil {
			project.Terraform = &Terraform{}
		}
		if project.Terraform.Version == "" {
			if c.defaultTerraformVersion != "" {
				project.Terraform.Version = c.defaultTerraformVersion
			} else {
				project.Terraform.Version = latestVersion
			}
		}
	}
	return nil
}

type Project struct {
	Name           string     `yaml:"name" validate:"required"`
	Dir            string     `yaml:"dir" validate:"required"`
	Workspace      string     `yaml:"workspace"`
	Terraform      *Terraform `yaml:"terraform"`
	Plan           *Plan      `yaml:"plan" validate:"required"`
	Apply          *Apply     `yaml:"apply"`
	LockLabelColor string     `yaml:"lock_label_color"`
}

// HasModifiedFiles reports whether any of files is inside the project directory,
// including its subdirectories. files are slash-separated paths relative to the
// repository root, as returned by GitHub.
func (p *Project) HasModifiedFiles(files []string) bool {
	dir := path.Clean(p.Dir)
	for _, file := range files {
		if isInDir(dir, path.Clean(file)) {
			return true
		}
	}
	return false
}

// isInDir compares whole path elements, so that "test/aws" does not contain "test/aws-prod/main.tf".
func isInDir(dir, file string) bool {
	if dir == "." {
		return true
	}
	return strings.HasPrefix(file, dir+"/")
}

// IsChangedBy reports whether any of files changes the project: it matches plan.paths,
// which may point outside dir (e.g. "../modules/**"), or it is inside dir.
func (p *Project) IsChangedBy(files []string) bool {
	return p.Plan.HasMatchedPaths(p.Dir, files) || p.HasModifiedFiles(files)
}

// defaultWorkspace is the workspace Terraform uses when none is selected.
const defaultWorkspace = "default"

// InWorkspace reports whether the project runs in workspace.
// An empty workspace, in the project or in the argument, is the default workspace.
func (p *Project) InWorkspace(workspace string) bool {
	return workspaceOrDefault(p.Workspace) == workspaceOrDefault(workspace)
}

func workspaceOrDefault(workspace string) string {
	if workspace == "" {
		return defaultWorkspace
	}
	return workspace
}

type Projects []*Project

type Terraform struct {
	Version           string            `yaml:"version"`
	ExecPath          string            `yaml:"exec_path"`
	Vars              []string          `yaml:"vars"`
	VarFiles          []string          `yaml:"var_files"`
	BackendConfigPath string            `yaml:"backend_config_path"`
	BackendConfig     map[string]string `yaml:"backend_config"`
}

func (t *Terraform) GetVersion() string {
	if t == nil {
		return ""
	}
	return t.Version
}

// validateVersion checks that the version is one that mu can install and compare with the output of
// terraform version. That is written in full, so neither 1.9 nor v1.9.8 would ever match.
func (t *Terraform) validateVersion() error {
	ver := t.GetVersion()
	if ver == "" || strings.EqualFold(ver, latestVersion) {
		return nil
	}
	if parsed, err := version.NewVersion(ver); err != nil || parsed.String() != ver {
		return fmt.Errorf("invalid Terraform version %q in terraform.version or default_terraform_version: "+
			"it must be an exact version such as 1.9.8, or %s: %w", ver, latestVersion, ErrInvalidConfig)
	}
	return nil
}

func (t *Terraform) GetExecPath() string {
	if t == nil {
		return ""
	}
	return t.ExecPath
}

func (t *Terraform) GetVars() []string {
	if t == nil {
		return nil
	}
	return t.Vars
}

func (t *Terraform) GetVarFiles() []string {
	if t == nil {
		return nil
	}
	return t.VarFiles
}

func (t *Terraform) GetBackendConfigPath() string {
	if t == nil {
		return ""
	}
	return t.BackendConfigPath
}

func (t *Terraform) GetBackendConfig() map[string]string {
	if t == nil {
		return nil
	}
	return t.BackendConfig
}

type Plan struct {
	Paths []string `yaml:"paths" validate:"required,gt=0,dive,required"`
	Auto  bool     `yaml:"auto"`
}

// pathPattern returns the pattern path of plan.paths, which is relative to baseDir, relative to
// the repository root, and whether it is an exclusion ("!").
func pathPattern(baseDir, path string) (pattern string, exclusion bool) {
	path, exclusion = strings.CutPrefix(strings.TrimSpace(path), "!")
	return filepath.Join(baseDir, path), exclusion
}

// validatePaths returns an error for the first of plan.paths that is not a valid pattern.
// HasMatchedPaths matches nothing with such a pattern, so the project would never be planned.
func (p *Plan) validatePaths(baseDir string) error {
	for _, path := range p.Paths {
		// Check the pattern without "!": the matcher skips an exclusion when nothing matched before
		// it. Some mistakes show up only when the matcher compiles the pattern to match a file.
		pattern, _ := pathPattern(baseDir, path)
		matcher, err := patternmatcher.New([]string{pattern})
		if err == nil {
			_, err = matcher.MatchesOrParentMatches("main.tf")
		}
		if err != nil {
			return fmt.Errorf("invalid plan.paths pattern %q: %w", path, err)
		}
	}
	return nil
}

// HasMatchedPaths reports whether plan.paths, relative to baseDir, match any of files. Validate
// makes sure that the patterns are valid; an invalid one matches nothing.
func (p *Plan) HasMatchedPaths(baseDir string, files []string) bool {
	patterns := make([]string, 0, len(p.Paths))
	for _, path := range p.Paths {
		pattern, exclusion := pathPattern(baseDir, path)
		if exclusion {
			pattern = "!" + pattern
		}
		patterns = append(patterns, pattern)
	}
	matcher, err := patternmatcher.New(patterns)
	if err != nil {
		return false
	}
	for _, file := range files {
		matched, err := matcher.MatchesOrParentMatches(file)
		if err != nil {
			continue
		}
		if matched {
			return true
		}
	}
	return false
}

type Apply struct {
	RequireApprovals  int   `yaml:"require_approvals"`
	RequireMergeable  *bool `yaml:"require_mergeable"`
	RequireUndiverged *bool `yaml:"require_undiverged"`
}

// GetRequireMergeable reports whether GitHub has to allow merging the pull request before it is
// applied. It is the default.
func (a *Apply) GetRequireMergeable() bool {
	return a == nil || a.RequireMergeable == nil || *a.RequireMergeable
}

// GetRequireUndiverged reports whether a plan is applied only if the base branch has not changed the
// project since. It is the default.
func (a *Apply) GetRequireUndiverged() bool {
	return a == nil || a.RequireUndiverged == nil || *a.RequireUndiverged
}

// stricter returns the stricter one of each condition in a and b.
func (a *Apply) stricter(b *Apply) *Apply {
	return &Apply{
		RequireApprovals:  max(a.GetRequireApprovals(), b.GetRequireApprovals()),
		RequireMergeable:  new(a.GetRequireMergeable() || b.GetRequireMergeable()),
		RequireUndiverged: new(a.GetRequireUndiverged() || b.GetRequireUndiverged()),
	}
}

func (a *Apply) GetRequireApprovals() int {
	if a == nil {
		return 0
	}
	return a.RequireApprovals
}

type options struct {
	defaultTerraformVersion string
}

type Option func(o *options)

func WithDefaultTerraformVersion(version string) Option {
	return func(o *options) {
		o.defaultTerraformVersion = version
	}
}

// Load reads the config file at filePath. See Parse.
func Load(filePath string, opts ...Option) (*Config, error) {
	file, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}
	return Parse(file, opts...)
}

// Parse parses the content of a config file. It returns an error for keys that do not exist, since
// a mistyped key such as require_approval would otherwise turn off the setting unnoticed.
func Parse(data []byte, opts ...Option) (*Config, error) {
	o := &options{}
	for i := range opts {
		opts[i](o)
	}
	expanded := os.ExpandEnv(string(data))
	cfg := &Config{
		defaultTerraformVersion: o.defaultTerraformVersion,
	}
	decoder := yaml.NewDecoder(strings.NewReader(expanded))
	decoder.KnownFields(true)
	// An empty file is an empty config, which Validate reports.
	if err := decoder.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	return cfg, nil
}
