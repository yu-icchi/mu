package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/yu-icchi/mu/pkg/config"
	"github.com/yu-icchi/mu/pkg/git"
	"github.com/yu-icchi/mu/pkg/github"
	"github.com/yu-icchi/mu/pkg/log"
)

const (
	// planInfoExt is added to the name of a plan file for the file that has its planInfo.
	planInfoExt = ".json"
	// maxChangedFiles is the number of files that the comment about an outdated plan lists.
	maxChangedFiles = 10
)

// planInfo is what mu apply has to know about a plan besides the plan file. The artifact has both.
type planInfo struct {
	// BaseCommit is the commit of the base branch that was merged into the code that was planned. It is
	// the head of the pull request if the code was planned without merging the base branch, and empty if
	// mu could not find out.
	BaseCommit string `json:"base_commit"`
}

// newPlanInfo returns the planInfo for plans of the code that is checked out. sha is the head of the
// pull request.
func (a *App) newPlanInfo(ctx context.Context, sha string) *planInfo {
	commit, err := git.CheckedOut(ctx, a.repoDir)
	if err != nil {
		// As for checkCheckedOutCommit, git may not be installed.
		a.logger.Warn("could not find out the commit of the base branch that is planned", log.Error(err))
		return &planInfo{}
	}
	return &planInfo{BaseCommit: commit.BaseOf(sha)}
}

func (p *planInfo) write(path string) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func readPlanInfo(path string) (*planInfo, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- it was extracted from the artifact of the plan
	if err != nil {
		return nil, err
	}
	info := &planInfo{}
	if err := json.Unmarshal(data, info); err != nil {
		return nil, fmt.Errorf("read the information about the plan: %w", err)
	}
	return info, nil
}

// checkPlanOfBase returns an error, and explains it in a comment, when the base branch of pr changed
// the project after it was planned: what mu apply would apply is not what will be merged. infoPath is
// where the planInfo of the plan was extracted.
//
// Only files that match plan.paths count, as they do for deciding what to plan. The base branch moves
// with every merge, and most of them have nothing to do with the project.
func (a *App) checkPlanOfBase(
	ctx context.Context, pr *github.PullRequest, projectCfg *config.Project, infoPath string,
) error {
	if !projectCfg.Apply.GetRequireUndiverged() {
		return nil
	}
	reason, err := a.findBaseChange(ctx, pr, projectCfg, infoPath)
	if err != nil {
		return fmt.Errorf("check whether %s changed %s after the plan: %w", pr.BaseBranch, projectCfg.Name, err)
	}
	if reason == "" {
		return nil
	}
	// Like the message for a missing plan file, this one is hidden by the next plan.
	msg := fmt.Sprintf("%s\n:x: The saved plan of the `%s` project was not applied, because %s",
		muPlanMeta, projectCfg.Name, reason)
	if err := a.github.CreateIssueComment(ctx, pr.Number, msg); err != nil {
		return err
	}
	return fmt.Errorf("%w: %s", errOutdatedPlan, projectCfg.Name)
}

// findBaseChange returns why the plan is outdated, and what to do about it, or "" if it is not.
func (a *App) findBaseChange(
	ctx context.Context, pr *github.PullRequest, projectCfg *config.Project, infoPath string,
) (string, error) {
	const planAgain = "Please run `mu plan` again."
	info, err := readPlanInfo(infoPath)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Sprintf("it does not tell which commit of `%s` it was made with. "+
			"An earlier version of mu saved it. %s", pr.BaseBranch, planAgain), nil
	}
	if err != nil {
		return "", err
	}
	if info.BaseCommit == "" {
		a.logger.Warn("could not check whether the base branch changed the project after the plan, "+
			"since mu plan could not find out the commit", log.String("project", projectCfg.Name))
		return "", nil
	}

	// Without the base branch, the head is what the plan was made with. Another plan would be the same.
	isHead := info.BaseCommit == pr.HeadSHA
	changes, err := a.github.ListBranchChanges(ctx, info.BaseCommit, pr.BaseBranch)
	switch {
	case !isHead && errors.Is(err, github.ErrNotFound), err == nil && !isHead && !changes.HasCommit:
		return fmt.Sprintf("the commit of the base branch that it was made with (%s) is not on `%s`. %s",
			info.BaseCommit, pr.BaseBranch, planAgain), nil
	case err != nil:
		return "", err
	}

	todo := planAgain
	if isHead {
		todo = fmt.Sprintf("The plan was made without the changes of the base branch. "+
			"Please merge `%s` into the pull request, or rebase it.", pr.BaseBranch)
	}
	var files []string
	for _, file := range changes.Files {
		if projectCfg.Plan.HasMatchedPaths(projectCfg.Dir, []string{file}) {
			files = append(files, fmt.Sprintf("- `%s`\n", file))
		}
	}
	if len(files) > 0 {
		if more := len(files) - maxChangedFiles; more > 0 {
			files = append(files[:maxChangedFiles], fmt.Sprintf("- and %d more\n", more))
		}
		return fmt.Sprintf("`%s` has changed the project since:\n\n%s\n%s",
			pr.BaseBranch, strings.Join(files, ""), todo), nil
	}
	if !changes.IsComplete {
		return fmt.Sprintf("`%s` has changed so many files since that GitHub does not list them all. "+
			"Some may belong to the project. %s", pr.BaseBranch, todo), nil
	}
	return "", nil
}
