package app

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/yu-icchi/mu/pkg/action"
	"github.com/yu-icchi/mu/pkg/command"
	"github.com/yu-icchi/mu/pkg/config"
	"github.com/yu-icchi/mu/pkg/github"
	"github.com/yu-icchi/mu/pkg/terraform"
)

func (a *App) genStatusSource(commandType command.Type, projectName string) string {
	return fmt.Sprintf("mu/%s: %s", commandType, projectName)
}

func (a *App) updatePendingStatus(ctx context.Context, sha, projectName string, commandType command.Type) error {
	const desc = "in progress..."
	url := action.RunURL()
	src := a.genStatusSource(commandType, projectName)
	commitStatus := &github.CommitStatus{
		Sha:       sha,
		Status:    github.PendingStatus,
		TargetURL: url,
		Desc:      desc,
		Context:   src,
	}
	return a.github.CreateCommitStatus(ctx, commitStatus)
}

func (a *App) updateSuccessStatus(ctx context.Context, sha, projectName string, commandType command.Type, output *terraform.Output) error {
	url := action.RunURL()
	src := a.genStatusSource(commandType, projectName)
	var desc string
	switch commandType {
	case command.PlanType:
		desc = output.Result
	case command.ApplyType:
		desc = "Apply succeeded."
	}
	commitStatus := &github.CommitStatus{
		Sha:       sha,
		Status:    github.SuccessStatus,
		TargetURL: url,
		Desc:      desc,
		Context:   src,
	}
	return a.github.CreateCommitStatus(ctx, commitStatus)
}

func (a *App) updateFailureStatus(ctx context.Context, sha, projectName string, commandType command.Type) error {
	const desc = "failed."
	url := action.RunURL()
	src := a.genStatusSource(commandType, projectName)
	commitStatus := &github.CommitStatus{
		Sha:       sha,
		Status:    github.FailureStatus,
		TargetURL: url,
		Desc:      desc,
		Context:   src,
	}
	return a.github.CreateCommitStatus(ctx, commitStatus)
}

// applyStatusSource is the commit status that tells whether everything that a pull request changes is
// applied. Unlike the statuses of the projects, every pull request gets it, so a branch protection
// rule can require it.
const applyStatusSource = "mu/apply"

// isApplyStatus reports whether name is a commit status that mu apply sets.
func isApplyStatus(name string) bool {
	return name == applyStatusSource || strings.HasPrefix(name, applyStatusSource+": ")
}

// canApply reports whether mu apply is enabled. Without it, nothing would ever complete the statuses
// that wait for it.
func (a *App) canApply() bool {
	return slices.Contains(a.allowCommands, string(command.ApplyType))
}

// updateNotAppliedStatus sets the mu apply status of a project whose plan or state changed at the
// commit sha, so that an earlier mu apply does not count anymore. If the new plan is empty, there is
// nothing to apply.
func (a *App) updateNotAppliedStatus(ctx context.Context, sha, projectName string, emptyPlan bool) error {
	if !a.canApply() {
		return nil
	}
	commitStatus := &github.CommitStatus{
		Sha:       sha,
		Status:    github.PendingStatus,
		TargetURL: action.RunURL(),
		Desc:      "Not applied yet.",
		Context:   a.genStatusSource(command.ApplyType, projectName),
	}
	if emptyPlan {
		commitStatus.Status = github.SuccessStatus
		commitStatus.Desc = "No changes to apply."
	}
	return a.github.CreateCommitStatus(ctx, commitStatus)
}

// updateApplyStatus sets applyStatusSource for the commit sha. projects are those that the pull request
// changes. applied has the ones that this run planned or applied, and whether they are applied now.
// The statuses that earlier runs set tell it for the others.
func (a *App) updateApplyStatus(
	ctx context.Context, sha string, projects config.Projects, applied map[string]bool,
) error {
	if !a.canApply() {
		return nil
	}
	succeeded, err := a.github.SucceededStatuses(ctx, sha)
	if err != nil {
		return err
	}
	var count int
	for _, project := range projects {
		isApplied, ok := applied[project.Name]
		if !ok {
			isApplied = succeeded[a.genStatusSource(command.ApplyType, project.Name)]
		}
		if isApplied {
			count++
		}
	}
	commitStatus := &github.CommitStatus{
		Sha:       sha,
		Status:    github.PendingStatus,
		TargetURL: action.RunURL(),
		Desc:      fmt.Sprintf("%d of %d projects applied.", count, len(projects)),
		Context:   applyStatusSource,
	}
	if count == len(projects) {
		commitStatus.Status = github.SuccessStatus
	}
	if len(projects) == 0 {
		commitStatus.Desc = "No project to apply."
	}
	return a.github.CreateCommitStatus(ctx, commitStatus)
}
