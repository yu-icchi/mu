package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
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
	modifiedFiles, err := a.github.ListFiles(ctx, prNum)
	if err != nil {
		return err
	}
	projects := a.findAutoPlanProjects(cfg, modifiedFiles)
	targets := a.findApplyTargets(cfg, modifiedFiles)
	if len(projects) == 0 {
		if err := a.updateApplyStatus(ctx, sha, targets, nil); err != nil {
			// The token of a pull request from a fork is read-only, and there is nothing else to do for this
			// one. mu plan sets the status later if a branch protection rule requires it.
			a.logger.Warn("could not set the status "+applyStatusSource, log.Error(err))
		}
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
	defer a.releaseProgressLabel(ctx, prNum)

	return a.planProjects(ctx, prNum, sha, projects, targets, &command.Plan{})
}

// planProjects plans projects at the commit sha and uploads their plan files. The projects do not
// depend on each other, so one that fails does not keep the others from being planned and
// uploaded. The error has every failure. targets are the projects that mu apply has to apply.
func (a *App) planProjects(
	ctx context.Context, prNum int, sha string, projects, targets config.Projects, cmd *command.Plan,
) error {
	// This commit may have been planned before, for example with other variables. Delete those
	// plans first: if this run fails or is cancelled, mu apply must not apply an outdated plan.
	// Plans of other commits have other names, so mu apply does not find them.
	artifactNames := make([]string, 0, len(projects))
	for _, project := range projects {
		artifactNames = append(artifactNames, a.genArtifactName(project.Name, project.Workspace, prNum, sha))
	}
	if err := a.github.DeleteArtifactsByNames(ctx, artifactNames); err != nil {
		return err
	}

	outputProjects := make(OutputProjects, 0, len(projects))
	artifacts := make([]*artifact.Artifact, 0, len(projects))
	applied := make(map[string]bool, len(projects))
	info := a.newPlanInfo(ctx, sha)
	var errs []error
	for i, project := range projects {
		out, err := a.tfPlan(ctx, prNum, sha, project, cmd)
		applied[project.Name] = err == nil && out.empty
		if err := a.updateNotAppliedStatus(ctx, sha, project.Name, applied[project.Name]); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", project.Name, err))
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", project.Name, err))
			if ctx.Err() != nil {
				break
			}
			continue
		}
		infoPath := filepath.Join(project.Dir, a.genPlanFilename(project.Name, project.Workspace, prNum)+planInfoExt)
		if err := info.write(infoPath); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", project.Name, err))
			continue
		}
		outputProjects = append(outputProjects, a.genOutputProject(project, "plan", out.result))
		artifacts = append(artifacts, &artifact.Artifact{
			Name:      artifactNames[i],
			Paths:     []string{out.path, infoPath},
			Overwrite: true,
		})
	}
	if len(artifacts) > 0 {
		if err := a.uploadPlans(outputProjects, artifacts); err != nil {
			errs = append(errs, err)
		}
	}
	if err := a.updateApplyStatus(ctx, sha, targets, applied); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// uploadPlans sets the outputs of the action for the planned projects, and has the next step of
// the action upload their plan files.
func (a *App) uploadPlans(projects OutputProjects, artifacts []*artifact.Artifact) error {
	if err := a.outputProjects(projects); err != nil {
		return err
	}
	err := artifact.UploadArtifacts(&artifact.UploadArtifactParams{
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

func (a *App) genOutputProject(project *config.Project, mode, result string) *OutputProject {
	return &OutputProject{
		Name:      project.Name,
		Dir:       project.Dir,
		Workspace: project.Workspace,
		Mode:      mode,
		Result:    result,
		ActionURL: action.RunURL(),
	}
}

// outputProjects sets the projects output of the action.
func (a *App) outputProjects(projects OutputProjects) error {
	str, err := json.Marshal(projects)
	if err != nil {
		return err
	}
	_ = a.action.Output("projects", string(str))
	return nil
}

// findApplyTargets returns the projects that have to be applied before the pull request that changed
// modifiedFiles is merged. They are those that mu apply applies without flags.
func (a *App) findApplyTargets(cfg *config.Config, modifiedFiles []string) config.Projects {
	return a.findProjectConfigs(cfg, "", "", modifiedFiles)
}

func (a *App) findAutoPlanProjects(cfg *config.Config, modifiedFiles []string) config.Projects {
	projects := make(config.Projects, 0, len(cfg.Projects))
	for _, project := range cfg.Projects {
		if !project.Plan.Auto {
			continue
		}
		if project.Plan.HasMatchedPaths(project.Dir, modifiedFiles) {
			projects = append(projects, project)
		}
	}
	return projects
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
	defer a.releaseProgressLabel(ctx, prNum)

	modifiedFiles, err := a.github.ListFiles(ctx, prNum)
	if err != nil {
		return err
	}

	targets := a.findApplyTargets(cfg, modifiedFiles)
	projects := a.findProjectConfigs(cfg, cmd.Project, cmd.Workspace, modifiedFiles)
	if len(projects) == 0 {
		const msg = "There is no project to run `mu plan` on."
		if err := a.github.CreateIssueComment(ctx, prNum, msg); err != nil {
			return err
		}
		return a.updateApplyStatus(ctx, sha, targets, nil)
	}

	projects = a.changedProjects(projects, modifiedFiles)
	if len(projects) == 0 {
		const msg = "The specified project could not be found."
		if err := a.github.CreateIssueComment(ctx, prNum, msg); err != nil {
			return err
		}
		return nil
	}
	return a.planProjects(ctx, prNum, sha, projects, targets, cmd)
}

// changedProjects returns the projects that modifiedFiles change. A project named with -p is
// found whether or not the pull request changes it.
func (a *App) changedProjects(projects config.Projects, modifiedFiles []string) config.Projects {
	changed := make(config.Projects, 0, len(projects))
	for _, project := range projects {
		if !project.IsChangedBy(modifiedFiles) {
			a.logger.Info("skip: not changed by this pull request", log.String("project", project.Name))
			continue
		}
		changed = append(changed, project)
	}
	return changed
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
	ctx context.Context, pr *github.PullRequest, cfg *config.Config, cmd *command.Apply,
) error {
	prNum, sha := pr.Number, pr.HeadSHA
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
	defer a.releaseProgressLabel(ctx, prNum)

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

	projects = a.changedProjects(projects, modifiedFiles)
	if len(projects) == 0 {
		const msg = "The specified project could not be found."
		if err := a.github.CreateIssueComment(ctx, prNum, msg); err != nil {
			return err
		}
		return nil
	}

	artifactNames := make([]string, 0, len(projects))
	for _, project := range projects {
		artifactNames = append(artifactNames, a.genArtifactName(project.Name, project.Workspace, prNum, sha))
	}
	artifacts, err := a.github.MultiGetArtifactsByNames(ctx, artifactNames)
	if err != nil {
		return err
	}
	planned := make(config.Projects, 0, len(projects))
	var skipped []string
	for i, project := range projects {
		if artifacts.Get(artifactNames[i]) == nil {
			skipped = append(skipped, fmt.Sprintf("`%s`", project.Name))
			continue
		}
		planned = append(planned, project)
	}
	switch {
	case len(planned) == 0:
		// tfApply explains that there is no plan to apply.
		planned = projects
	case len(skipped) > 0:
		// They may have been applied by an earlier mu apply that failed at another project.
		// Like the message for a missing plan file, this one is hidden by the next plan.
		msg := fmt.Sprintf("%s\nSkipped %s: there is no saved plan of the latest commit (%s). "+
			"Unless it was already applied, run `mu plan` and then `mu apply` again.",
			muPlanMeta, strings.Join(skipped, ", "), sha)
		if err := a.github.CreateIssueComment(ctx, prNum, msg); err != nil {
			return err
		}
	}

	applied := make(config.Projects, 0, len(planned))
	isApplied := make(map[string]bool, len(planned))
	outputProjects := make(OutputProjects, 0, len(planned))
	var (
		applyErr    error
		isMergeable bool
	)
	for _, project := range planned {
		if project.Apply.GetRequireMergeable() && !isMergeable {
			if err := a.checkMergeable(ctx, pr, cmd.Type()); err != nil {
				applyErr = fmt.Errorf("%s: %w", project.Name, err)
				break
			}
			isMergeable = true
		}
		artifactFile := artifacts.Get(a.genArtifactName(project.Name, project.Workspace, prNum, sha))
		out, err := a.tfApply(ctx, pr, project, artifactFile, reviews)
		if err != nil {
			applyErr = fmt.Errorf("%s: %w", project.Name, err)
			if !errors.Is(err, errNotFoundPlanFile) {
				isApplied[project.Name] = false
			}
			break
		}
		isApplied[project.Name] = true
		applied = append(applied, project)
		outputProjects = append(outputProjects, a.genOutputProject(project, "apply", out.result))
	}
	if len(isApplied) == 0 {
		return applyErr
	}
	statusErr := a.updateApplyStatus(ctx, sha, a.findApplyTargets(cfg, modifiedFiles), isApplied)
	if len(applied) == 0 {
		return errors.Join(applyErr, statusErr)
	}

	// Also when a later project failed: a plan can be applied only once, so mu apply can go on with
	// the others only if the plans that were applied are gone.
	return errors.Join(
		applyErr,
		statusErr,
		a.outputProjects(outputProjects),
		a.github.DeleteArtifacts(ctx, a.matchPlanArtifacts(applied, prNum)),
	)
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
	defer a.releaseProgressLabel(ctx, prNum)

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

	artifactName := a.genArtifactName(project.Name, project.Workspace, prNum, sha)
	artifacts, err := a.github.MultiGetArtifactsByNames(ctx, []string{artifactName})
	if err != nil {
		return err
	}
	if artifactFile := artifacts.Get(artifactName); artifactFile == nil {
		return errNotFoundPlanFile
	}

	importErr := a.tfImport(ctx, prNum, project, cmd)
	statusErr := a.stateChanged(ctx, sha, project, a.findApplyTargets(cfg, modifiedFiles), importErr)
	if importErr != nil {
		return errors.Join(importErr, statusErr)
	}

	// The Terraform state file may have changed, so the plan file will be deleted.
	return errors.Join(statusErr, a.github.DeleteArtifacts(ctx, a.matchPlanArtifacts(projects, prNum)))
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
	defer a.releaseProgressLabel(ctx, prNum)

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

	err = a.tfStateRm(ctx, prNum, projects[0], cmd)
	if cmd.DryRun {
		return err
	}
	return errors.Join(err, a.stateChanged(ctx, sha, projects[0], a.findApplyTargets(cfg, modifiedFiles), err))
}

// stateChanged resets the mu apply statuses after a command that changes the state of project, which
// has to be planned again. err is the error of the command, which may have changed the state before it
// failed, unless another pull request has locked the project.
func (a *App) stateChanged(
	ctx context.Context, sha string, project *config.Project, targets config.Projects, err error,
) error {
	if errors.Is(err, errAlreadyLocked) {
		return nil
	}
	return errors.Join(
		a.updateNotAppliedStatus(ctx, sha, project.Name, false),
		a.updateApplyStatus(ctx, sha, targets, map[string]bool{project.Name: false}),
	)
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

// genArtifactName returns the name of the artifact that holds the plan of a project at the commit
// sha. The commit is a part of the name so that mu apply finds only plans of the commit it
// applies, and not one left from before the last push.
func (a *App) genArtifactName(name, workspace string, prNum int, sha string) string {
	return a.genArtifactBaseName(name, workspace, prNum) + "_" + sha
}

func (a *App) genArtifactBaseName(name, workspace string, prNum int) string {
	name = artifactNameEscaper.Replace(name)
	workspace = artifactNameEscaper.Replace(workspace)
	return fmt.Sprintf("mu_%s_%s_%d", name, workspace, prNum)
}

// artifactCommitRegex matches the commit, a SHA-1 or SHA-256 hash, at the end of an artifact name.
var artifactCommitRegex = regexp.MustCompile("_(?:[0-9a-f]{40}|[0-9a-f]{64})$")

// matchPlanArtifacts returns a function that reports whether an artifact holds a plan of one of
// projects for the pull request prNum, whatever the commit. It takes the name of the artifact.
func (a *App) matchPlanArtifacts(projects config.Projects, prNum int) func(name string) bool {
	baseNames := make(map[string]bool, len(projects))
	for _, project := range projects {
		baseNames[a.genArtifactBaseName(project.Name, project.Workspace, prNum)] = true
	}
	return func(name string) bool {
		// Versions of mu up to v0.0.12 saved plans under the name without a commit.
		return baseNames[artifactCommitRegex.ReplaceAllString(name, "")]
	}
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
	return a.attachNewLabel(ctx, prNum, label)
}

// releaseProgressLabel deletes the in-progress label at the end of a command, also when the run was
// cancelled: ctx is done by then, and a request with it would leave the label and block the pull
// request until someone comments mu unlock.
func (a *App) releaseProgressLabel(ctx context.Context, prNum int) {
	if err := a.deleteProgressLabel(context.WithoutCancel(ctx), prNum); err != nil {
		a.logger.Error(err.Error())
	}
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
	messages := a.splitMessages(comment)
	for _, msg := range messages {
		if err := a.github.CreateIssueComment(ctx, prNum, msg); err != nil {
			return err
		}
	}
	return nil
}
