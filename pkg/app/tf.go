package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yu-icchi/mu/pkg/action"
	"github.com/yu-icchi/mu/pkg/artifact"
	"github.com/yu-icchi/mu/pkg/command"
	"github.com/yu-icchi/mu/pkg/config"
	"github.com/yu-icchi/mu/pkg/github"
	"github.com/yu-icchi/mu/pkg/log"
	"github.com/yu-icchi/mu/pkg/terraform"
)

type (
	OutputProject struct {
		Name      string `json:"name"`
		Dir       string `json:"dir"`
		Workspace string `json:"workspace"`
		Mode      string `json:"mode"`
		Result    string `json:"result"`
		ActionURL string `json:"action_url"`
	}
	OutputProjects []*OutputProject
)

func (a *App) executeTerraformAutoPlan(
	ctx context.Context, prNum int, sha string, cfg *config.Config,
) error {
	projects, err := a.findAutoPlanProjects(ctx, prNum, cfg)
	if err != nil {
		return err
	}
	if len(projects) == 0 {
		return nil
	}

	// Duplicate execution prevention
	if err := a.createProgressLabel(ctx, prNum, sha); err != nil {
		if github.IsErrAlreadyExists(err) {
			if err := a.outputFailedProgress(ctx, prNum); err != nil {
				return err
			}
			return nil
		}
		return err
	}
	defer func() {
		if err := a.deleteProgressLabel(ctx, prNum); err != nil {
			a.logger.Error(err.Error())
		}
	}()

	outputProjects := make(OutputProjects, 0, len(projects))
	artifacts := make([]*artifact.Artifact, 0, len(projects))
	for _, project := range projects {
		out, err := a.tfPlan(ctx, prNum, sha, project, &command.Plan{})
		if err != nil {
			return err
		}
		outputProjects = append(outputProjects, &OutputProject{
			Name:      project.Name,
			Dir:       project.Dir,
			Workspace: project.Workspace,
			Mode:      "plan",
			Result:    out.result,
			ActionURL: action.RunURL(),
		})
		artifacts = append(artifacts, &artifact.Artifact{
			Name:      a.genArtifactName(project.Name, project.Workspace, prNum),
			Path:      out.path,
			Overwrite: true,
		})
	}

	outputProjectsStr, err := json.Marshal(outputProjects)
	if err != nil {
		return err
	}
	_ = a.action.Output("projects", string(outputProjectsStr))

	err = artifact.UploadArtifacts(&artifact.UploadArtifactParams{
		Version:       a.uploadArtifactVersion,
		Dir:           a.uploadArtifactDir,
		Artifacts:     artifacts,
		RetentionDays: a.planRetentionDays,
	})
	if err != nil {
		return err
	}
	_ = a.action.Output("upload_artifact", "true")
	return nil
}

func (a *App) findAutoPlanProjects(ctx context.Context, prNum int, cfg *config.Config) ([]*config.Project, error) {
	modifiedFiles, err := a.github.ListFiles(ctx, prNum)
	if err != nil {
		return nil, err
	}
	projects := make([]*config.Project, 0, len(cfg.Projects))
	for _, project := range cfg.Projects {
		if !project.Plan.Auto {
			continue
		}
		if project.Plan.HasMatchedPaths(project.Dir, modifiedFiles) {
			projects = append(projects, project)
		}
	}
	return projects, nil
}

func (a *App) executeTerraformPlan(
	ctx context.Context, prNum int, sha string, cfg *config.Config, cmd *command.Plan,
) error {
	// Duplicate execution prevention
	if err := a.createProgressLabel(ctx, prNum, sha); err != nil {
		if github.IsErrAlreadyExists(err) {
			if err := a.outputFailedProgress(ctx, prNum); err != nil {
				return err
			}
			return nil
		}
		return err
	}
	defer func() {
		if err := a.deleteProgressLabel(ctx, prNum); err != nil {
			a.logger.Error(err.Error())
		}
	}()

	modifiedFiles, err := a.github.ListFiles(ctx, prNum)
	if err != nil {
		return err
	}

	projects := a.findProjectConfigs(cfg, cmd.Project, cmd.Workspace, modifiedFiles)
	if len(projects) == 0 {
		const msg = "There is no project to run `mu plan` on."
		if err := a.github.CreateIssueComment(ctx, prNum, msg); err != nil {
			return err
		}
		return nil
	}

	outputProjects := make(OutputProjects, 0, len(projects))
	artifacts := make([]*artifact.Artifact, 0, len(projects))
	for _, project := range projects {
		// A project named with -p is found whether or not this pull request changes it.
		if !project.IsChangedBy(modifiedFiles) {
			a.logger.Info("skip: not changed by this pull request", log.String("project", project.Name))
			continue
		}

		out, err := a.tfPlan(ctx, prNum, sha, project, cmd)
		if err != nil {
			return err
		}
		outputProjects = append(outputProjects, &OutputProject{
			Name:      project.Name,
			Dir:       project.Dir,
			Workspace: project.Workspace,
			Mode:      "plan",
			Result:    out.result,
			ActionURL: action.RunURL(),
		})
		artifacts = append(artifacts, &artifact.Artifact{
			Name:      a.genArtifactName(project.Name, project.Workspace, prNum),
			Path:      out.path,
			Overwrite: true,
		})
	}
	if len(outputProjects) == 0 {
		const msg = "The specified project could not be found."
		if err := a.github.CreateIssueComment(ctx, prNum, msg); err != nil {
			return err
		}
		return nil
	}

	outputProjectsStr, err := json.Marshal(outputProjects)
	if err != nil {
		return err
	}
	_ = a.action.Output("projects", string(outputProjectsStr))

	err = artifact.UploadArtifacts(&artifact.UploadArtifactParams{
		Version:       a.uploadArtifactVersion,
		Dir:           a.uploadArtifactDir,
		Artifacts:     artifacts,
		RetentionDays: a.planRetentionDays,
	})
	if err != nil {
		return err
	}
	_ = a.action.Output("upload_artifact", "true")
	return nil
}

// findProjectConfigs returns the projects a command targets. Given a project name (-p), it
// returns the project with that name, whether or not modifiedFiles change it. Otherwise it
// returns the projects whose plan.paths match modifiedFiles. A workspace (-w) narrows either
// down to the projects in that workspace.
func (a *App) findProjectConfigs(
	cfg *config.Config, project, workspace string, modifiedFiles []string,
) config.Projects {
	projects := make([]*config.Project, 0, len(cfg.Projects))
	for _, prj := range cfg.Projects {
		if project != "" && prj.Name != project {
			continue
		}
		if workspace != "" && !prj.InWorkspace(workspace) {
			continue
		}
		if project == "" && !prj.Plan.HasMatchedPaths(prj.Dir, modifiedFiles) {
			continue
		}
		projects = append(projects, prj)
	}
	return projects
}

func (a *App) executeTerraformApply(
	ctx context.Context, prNum int, sha string, cfg *config.Config, cmd *command.Apply,
) error {
	// Duplicate execution prevention
	if err := a.createProgressLabel(ctx, prNum, sha); err != nil {
		if github.IsErrAlreadyExists(err) {
			if err := a.outputFailedProgress(ctx, prNum); err != nil {
				return err
			}
			return nil
		}
		return err
	}
	defer func() {
		if err := a.deleteProgressLabel(ctx, prNum); err != nil {
			a.logger.Error(err.Error())
		}
	}()

	modifiedFiles, err := a.github.ListFiles(ctx, prNum)
	if err != nil {
		return err
	}
	reviews, err := a.github.ListReviews(ctx, prNum)
	if err != nil {
		return err
	}

	projects := a.findProjectConfigs(cfg, cmd.Project, cmd.Workspace, modifiedFiles)
	if len(projects) == 0 {
		const msg = "There is no project to plan."
		if err := a.github.CreateIssueComment(ctx, prNum, msg); err != nil {
			return err
		}
		return nil
	}

	artifactNames := make([]string, 0, len(projects))
	for _, project := range projects {
		artifactName := a.genArtifactName(project.Name, project.Workspace, prNum)
		artifactNames = append(artifactNames, artifactName)
	}
	artifacts, err := a.github.MultiGetArtifactsByNames(ctx, artifactNames)
	if err != nil {
		return err
	}

	outputProjects := make(OutputProjects, 0, len(projects))
	deleteArtifactNames := make([]string, 0, len(projects))
	for _, project := range projects {
		// A project named with -p is found whether or not this pull request changes it.
		if !project.IsChangedBy(modifiedFiles) {
			a.logger.Info("skip: not changed by this pull request", log.String("project", project.Name))
			continue
		}

		artifactName := a.genArtifactName(project.Name, project.Workspace, prNum)
		artifactFile := artifacts.Get(artifactName)
		out, err := a.tfApply(ctx, prNum, sha, project, artifactFile, reviews)
		if err != nil {
			return err
		}
		outputProjects = append(outputProjects, &OutputProject{
			Name:      project.Name,
			Dir:       project.Dir,
			Workspace: project.Workspace,
			Mode:      "apply",
			Result:    out.result,
			ActionURL: action.RunURL(),
		})
		deleteArtifactNames = append(deleteArtifactNames, artifactName)
	}
	if len(outputProjects) == 0 {
		const msg = "The specified project could not be found."
		if err := a.github.CreateIssueComment(ctx, prNum, msg); err != nil {
			return err
		}
		return nil
	}

	outputProjectsStr, err := json.Marshal(outputProjects)
	if err != nil {
		return err
	}
	_ = a.action.Output("projects", string(outputProjectsStr))

	if err := a.github.DeleteArtifactsByNames(ctx, deleteArtifactNames); err != nil {
		return err
	}
	return nil
}

func (a *App) executeTerraformImport(
	ctx context.Context, prNum int, sha string, cfg *config.Config, cmd *command.Import,
) error {
	// Duplicate execution prevention
	if err := a.createProgressLabel(ctx, prNum, sha); err != nil {
		if github.IsErrAlreadyExists(err) {
			if err := a.outputFailedProgress(ctx, prNum); err != nil {
				return err
			}
			return nil
		}
		return err
	}
	defer func() {
		if err := a.deleteProgressLabel(ctx, prNum); err != nil {
			a.logger.Error(err.Error())
		}
	}()

	modifiedFiles, err := a.github.ListFiles(ctx, prNum)
	if err != nil {
		return err
	}

	projects := a.findProjectConfigs(cfg, cmd.Project, cmd.Workspace, modifiedFiles)
	if len(projects) != 1 {
		const msg = "Please limit to one target project."
		if err := a.github.CreateIssueComment(ctx, prNum, msg); err != nil {
			return err
		}
		return nil
	}
	project := projects[0]

	artifactName := a.genArtifactName(project.Name, project.Workspace, prNum)
	artifactNames := []string{artifactName}
	artifacts, err := a.github.MultiGetArtifactsByNames(ctx, artifactNames)
	if err != nil {
		return err
	}
	if artifactFile := artifacts.Get(artifactName); artifactFile == nil {
		return errNotFoundPlanFile
	}

	if err := a.tfImport(ctx, prNum, project, cmd); err != nil {
		return err
	}

	// The Terraform state file may have changed, so the plan file will be deleted.
	if err := a.github.DeleteArtifactsByNames(ctx, artifactNames); err != nil {
		return err
	}
	return nil
}

func (a *App) executeTerraformStateRm(
	ctx context.Context, prNum int, sha string, cfg *config.Config, cmd *command.StateRm,
) error {
	// Duplicate execution prevention
	if err := a.createProgressLabel(ctx, prNum, sha); err != nil {
		if github.IsErrAlreadyExists(err) {
			if err := a.outputFailedProgress(ctx, prNum); err != nil {
				return err
			}
			return nil
		}
		return err
	}
	defer func() {
		if err := a.deleteProgressLabel(ctx, prNum); err != nil {
			a.logger.Error(err.Error())
		}
	}()

	modifiedFiles, err := a.github.ListFiles(ctx, prNum)
	if err != nil {
		return err
	}

	projects := a.findProjectConfigs(cfg, cmd.Project, cmd.Workspace, modifiedFiles)
	if len(projects) != 1 {
		const msg = "Please limit to one target project."
		if err := a.github.CreateIssueComment(ctx, prNum, msg); err != nil {
			return err
		}
		return nil
	}

	if err := a.tfStateRm(ctx, prNum, projects[0], cmd); err != nil {
		return err
	}
	return nil
}

func (a *App) genTerraform(cfg *config.Project) terraform.Terraform {
	tf := a.terraform
	if tf == nil {
		version := cfg.Terraform.GetVersion()
		if version == "" {
			version = terraform.LatestVersion
		}
		tf = terraform.New(&terraform.Params{
			Version:  version,
			WorkDir:  cfg.Dir,
			ExecPath: cfg.Terraform.GetExecPath(),
		})
	}
	if a.masker != nil {
		tf = &maskedTerraform{tf: tf, masker: a.masker}
	}
	return tf
}

// artifactNameEscaper escapes the characters that actions/upload-artifact rejects in artifact
// names and in the paths of uploaded files, as %XX. "%" itself is escaped too, so that
// different project names never share an artifact.
var artifactNameEscaper = strings.NewReplacer(
	"%", "%25",
	"/", "%2F",
	`\`, "%5C",
	":", "%3A",
	`"`, "%22",
	"<", "%3C",
	">", "%3E",
	"|", "%7C",
	"*", "%2A",
	"?", "%3F",
	"\r", "%0D",
	"\n", "%0A",
)

func (a *App) genPlanFilename(name, workspace string, prNum int) string {
	name = artifactNameEscaper.Replace(name)
	workspace = artifactNameEscaper.Replace(workspace)
	return fmt.Sprintf("%s_%s_%d.tfplan", name, workspace, prNum)
}

func (a *App) genArtifactName(name, workspace string, prNum int) string {
	name = artifactNameEscaper.Replace(name)
	workspace = artifactNameEscaper.Replace(workspace)
	return fmt.Sprintf("mu_%s_%s_%d", name, workspace, prNum)
}

func (a *App) genProgressLabel(prNum int) string {
	return fmt.Sprintf("mu_in_progress_%d", prNum)
}

func (a *App) createProgressLabel(ctx context.Context, prNum int, sha string) error {
	label := a.genProgressLabel(prNum)
	var desc string
	if sha != "" {
		desc = fmt.Sprintf("commit: %s", sha)
	}
	if err := a.github.CreateLabel(ctx, label, desc, ""); err != nil {
		return err
	}
	return a.github.AddPullRequestLabels(ctx, prNum, []string{label})
}

func (a *App) deleteProgressLabel(ctx context.Context, prNum int) error {
	label := a.genProgressLabel(prNum)
	return a.github.DeleteLabel(ctx, label)
}

func (a *App) outputFailedProgress(ctx context.Context, prNum int) error {
	label := a.genProgressLabel(prNum)
	msg := fmt.Sprintf("Error: The operation was canceled because #%d is currently in progress. Please remove the %q label to retry.", prNum, label)
	return a.github.CreateIssueComment(ctx, prNum, msg)
}

func (a *App) outputInitFailedSummary(cfg *config.Project, log string) {
	summary := new(strings.Builder)
	summary.WriteString(fmt.Sprintf("## %s\n\n", cfg.Name))
	summary.WriteString(":x: **Init Failed**\n")
	summary.WriteString(fmt.Sprintf("project=%s workspace=%s\n", cfg.Name, cfg.Workspace))
	summary.WriteString("<details><summary>Show Output</summary>\n")
	summary.WriteString("\n```\n")
	summary.WriteString(log)
	summary.WriteString("\n```\n")
	summary.WriteString("</details>\n")
	_ = a.action.AddStepSummary(summary.String())
}

func (a *App) outputInitFailedResult(
	ctx context.Context, prNum int, cfg *config.Project, out *terraform.Output,
) error {
	comment := a.initFailedMessage(cfg, out)
	messages := a.splitMessages(strings.NewReader(comment))
	for _, msg := range messages {
		if err := a.github.CreateIssueComment(ctx, prNum, msg); err != nil {
			return err
		}
	}
	return nil
}
