package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yu-icchi/mu/pkg/action"
	"github.com/yu-icchi/mu/pkg/archive"
	"github.com/yu-icchi/mu/pkg/command"
	"github.com/yu-icchi/mu/pkg/config"
	"github.com/yu-icchi/mu/pkg/encryption"
	"github.com/yu-icchi/mu/pkg/git"
	"github.com/yu-icchi/mu/pkg/github"
	"github.com/yu-icchi/mu/pkg/log"
	"github.com/yu-icchi/mu/pkg/mask"
	"github.com/yu-icchi/mu/pkg/terraform"
)

// PlanEncryptionKeyEnv is the environment variable that holds the key plan files are
// encrypted with. Plan files are not encrypted when it is not set.
const PlanEncryptionKeyEnv = "MU_PLAN_ENCRYPTION_KEY"

type Release struct {
	Version string
	Commit  string
	Date    string
}

type App struct {
	terraform               terraform.Terraform
	github                  github.Github
	action                  *action.Action
	archiver                archive.Archive
	configPath              string
	defaultTerraformVersion string
	uploadArtifactVersion   string
	uploadArtifactDir       string
	allowCommands           []string
	logger                  log.Logger
	disableSummaryLog       bool
	emojiReaction           string
	release                 *Release
	// planEncryptor encrypts plan files before they are uploaded. nil leaves them plain.
	planEncryptor *encryption.Encryptor
	// masker masks sensitive values in the output of Terraform. nil masks nothing.
	masker *mask.Masker
	// planRetentionDays is the number of days to keep plan files in the artifacts. 0 keeps them
	// for the repository's artifact retention period.
	planRetentionDays int
	// repoDir is the root of the checked out repository.
	repoDir string
}

type Params struct {
	Github                  github.Github
	ConfigPath              string
	DefaultTerraformVersion string
	UploadArtifactVersion   string
	UploadArtifactDir       string
	AllowCommands           []string
	DisableSummaryLog       bool
	EmojiReaction           string
	Release                 *Release
	// PlanEncryptor encrypts plan files before they are uploaded. nil leaves them plain.
	PlanEncryptor *encryption.Encryptor
	// Masker masks sensitive values in the output of Terraform. nil masks nothing.
	Masker *mask.Masker
	// PlanRetentionDays is the number of days to keep plan files in the artifacts. 0 keeps them
	// for the repository's artifact retention period.
	PlanRetentionDays int
}

func New(params *Params) *App {
	return &App{
		terraform:               nil,
		github:                  params.Github,
		action:                  action.New(os.Stdout),
		archiver:                archive.NewZipArchiver(),
		configPath:              params.ConfigPath,
		defaultTerraformVersion: params.DefaultTerraformVersion,
		uploadArtifactVersion:   params.UploadArtifactVersion,
		uploadArtifactDir:       params.UploadArtifactDir,
		allowCommands:           params.AllowCommands,
		logger:                  log.New(os.Stdout),
		disableSummaryLog:       params.DisableSummaryLog,
		emojiReaction:           params.EmojiReaction,
		release:                 params.Release,
		planEncryptor:           params.PlanEncryptor,
		masker:                  params.Masker,
		planRetentionDays:       params.PlanRetentionDays,
		// The directories of the projects are relative to both the root of the repository and
		// the working directory, so these are the same.
		repoDir: ".",
	}
}

func (a *App) Execute(ctx context.Context) error {
	event, err := a.github.Event()
	if err != nil {
		return err
	}
	switch e := event.(type) {
	case *github.PullRequestEvent:
		return a.executePullRequestEvent(ctx, e)
	case *github.IssueCommentEvent:
		return a.executeIssueCommentEvent(ctx, e)
	default:
		return nil
	}
}

func (a *App) executePullRequestEvent(ctx context.Context, event *github.PullRequestEvent) error {
	eventAction := event.GetAction()
	switch eventAction {
	case github.Opened, github.Synchronize, github.Reopened, github.Closed:
	default:
		return nil
	}

	cfg, err := config.Load(a.configPath, config.WithDefaultTerraformVersion(a.defaultTerraformVersion))
	if err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil {
		return err
	}

	prNum := event.Number()
	if eventAction == github.Closed {
		return a.executeUnlock(ctx, prNum, cfg, &command.Unlock{})
	}
	// The event has the commit that the workflow checked out. The pull request itself may have
	// newer commits by now, and this plan must not pass for a plan of those.
	return a.executeTerraformAutoPlan(ctx, prNum, event.HeadSHA(), cfg)
}

func (a *App) executeIssueCommentEvent(ctx context.Context, event *github.IssueCommentEvent) error {
	if event.GetAction() != github.Created {
		return nil
	}

	comment := event.GetComment()
	muCmd, err := command.Parse(comment.GetBody())
	if err != nil {
		return nil
	}

	prNum := event.Number()
	// Everyone can comment on a pull request in a public repository. The usage is no secret.
	if muCmd.Type() != command.HelpType {
		if err := a.checkCommenter(ctx, prNum, comment.GetUser().GetLogin(), muCmd.Type()); err != nil {
			return err
		}
	}

	if a.emojiReaction != "" {
		if err := a.github.CreateIssueCommentReaction(ctx, comment.GetID(), a.emojiReaction); err != nil {
			return err
		}
	}

	if muCmd.Type() != command.HelpType && !slices.Contains(a.allowCommands, string(muCmd.Type())) {
		msg := a.unknownCommandMessage(string(muCmd.Type()), a.allowCommands)
		if err := a.github.CreateIssueComment(ctx, prNum, msg); err != nil {
			return err
		}
		return nil
	}

	pr, err := a.github.GetPullRequest(ctx, prNum)
	if err != nil {
		return err
	}
	switch muCmd.Type() {
	case command.HelpType, command.UnlockType:
		// mu unlock runs on any pull request, so that locks taken by an auto plan can be released.
	case command.PlanType, command.ApplyType:
		// Reviewers need the plan, so it cannot wait for their approval. mu apply checks the merge state
		// for each project, since not every project requires it. With conflicts, there is no merge of the
		// latest commit to plan, and the pull request could not be merged after mu apply.
		if pr.HasConflicts() {
			return a.checkMergeable(ctx, pr, muCmd.Type())
		}
	default:
		if err := a.checkMergeable(ctx, pr, muCmd.Type()); err != nil {
			return err
		}
	}
	sha := pr.HeadSHA

	cfg, err := config.Load(a.configPath, config.WithDefaultTerraformVersion(a.defaultTerraformVersion))
	if err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil {
		return err
	}

	switch cmd := muCmd.(type) {
	case *command.Plan:
		if err := a.checkCheckedOutCommit(ctx, prNum, sha); err != nil {
			return err
		}
		return a.executeTerraformPlan(ctx, prNum, sha, cfg, cmd)
	case *command.Apply:
		if err := a.useApplyConditionsOfDefaultBranch(ctx, pr, cfg); err != nil {
			return err
		}
		return a.executeTerraformApply(ctx, pr, cfg, cmd)
	case *command.Unlock:
		return a.executeUnlock(ctx, prNum, cfg, cmd)
	case *command.Help:
		return a.executeHelp(ctx, prNum)
	case *command.Import:
		return a.executeTerraformImport(ctx, prNum, sha, cfg, cmd)
	case *command.StateRm:
		return a.executeTerraformStateRm(ctx, prNum, sha, cfg, cmd)
	default:
		return nil
	}
}

// checkCommenter returns an error, and explains it in a comment, when login, who commented the command,
// does not have write access to the repository. Terraform runs the code of the pull request with the
// credentials of the job, during mu plan too. The workflow can filter comments only by the association
// of the author, and members of the organization and collaborators may have read access only.
func (a *App) checkCommenter(ctx context.Context, prNum int, login string, commandType command.Type) error {
	canPush, err := a.github.CanPush(ctx, login)
	if err != nil {
		return fmt.Errorf("check the write access of %q: %w", login, err)
	}
	if canPush {
		return nil
	}
	msg := fmt.Sprintf(":x: `mu %s` was not run, because `%s` does not have write access to this repository.",
		commandType, login)
	if err := a.github.CreateIssueComment(ctx, prNum, msg); err != nil {
		return err
	}
	return fmt.Errorf("%w: %q", errNoWriteAccess, login)
}

// checkMergeable returns an error, and explains it in a comment, when GitHub does not allow merging pr.
// The statuses that mu apply sets do not count: a branch protection rule can require them, and only
// mu apply can complete them.
func (a *App) checkMergeable(ctx context.Context, pr *github.PullRequest, commandType command.Type) error {
	if pr.IsMergeable() {
		return nil
	}
	var reasons []string
	switch pr.MergeableState {
	case "blocked":
		blockers, err := a.github.MergeBlockers(ctx, pr.Number, pr.HeadSHA, isApplyStatus)
		if err != nil {
			return fmt.Errorf("find out why merging the pull request is blocked: %w", err)
		}
		if len(blockers) == 0 {
			return nil
		}
		reasons = blockers
	case "dirty":
		reasons = []string{"it has conflicts with the base branch"}
	case "behind":
		reasons = []string{"it is not up to date with the base branch"}
	case "draft":
		reasons = []string{"it is a draft"}
	case "unknown":
		reasons = []string{"GitHub is still checking whether it can be merged. Please try again in a moment"}
	default:
		reasons = []string{fmt.Sprintf("its merge state is `%s`", pr.MergeableState)}
	}

	// The next plan or apply hides the comment.
	meta := muApplyMeta
	if commandType == command.PlanType {
		meta = muPlanMeta
	}
	msg := fmt.Sprintf("%s\n:x: `mu %s` was not run, because the pull request cannot be merged:\n\n- %s\n",
		meta, commandType, strings.Join(reasons, "\n- "))
	if err := a.github.CreateIssueComment(ctx, pr.Number, msg); err != nil {
		return err
	}
	return fmt.Errorf("%w: %s: %s", errNotMergeable, pr.MergeableState, strings.Join(reasons, ", "))
}

// checkCheckedOutCommit returns an error, and explains it in a comment, when the code that is
// checked out is not that of sha, the latest commit of the pull request. The workflow checks out
// the code before mu asks GitHub for the latest commit, so commits pushed in between are missing.
// The plan of the older code would then be saved as the plan of sha, and mu apply would apply it.
func (a *App) checkCheckedOutCommit(ctx context.Context, prNum int, sha string) error {
	commit, err := git.CheckedOut(ctx, a.repoDir)
	if err != nil {
		// mu itself does not need git, so go on without the check, e.g. in a container without git.
		a.logger.Warn("could not check that the latest commit is checked out", log.Error(err))
		return nil
	}
	if commit.HasCodeOf(sha) {
		return nil
	}
	// The next plan hides the comment.
	msg := fmt.Sprintf("%s\n:x: Nothing was planned, because the code that is checked out (%s) "+
		"is not that of the latest commit (%s). New commits may have been pushed after `mu plan`. "+
		"Please run `mu plan` again.", muPlanMeta, commit.SHA, sha)
	if err := a.github.CreateIssueComment(ctx, prNum, msg); err != nil {
		return err
	}
	return fmt.Errorf("%w: checked out %s, latest %s", errOutdatedCheckout, commit.SHA, sha)
}

// useApplyConditionsOfDefaultBranch replaces the apply conditions in cfg, the config file that is
// checked out, with those in the config file on the default branch. The checked out file is the one of
// the pull request, which could otherwise lower the number of approvals that it needs itself. The
// base branch would not do, since the author of a pull request chooses it. The default branch is also
// where GitHub takes the workflow for comments from.
func (a *App) useApplyConditionsOfDefaultBranch(
	ctx context.Context, pr *github.PullRequest, cfg *config.Config,
) error {
	path, err := a.configPathInRepo()
	if err != nil {
		return err
	}
	data, err := a.github.GetFile(ctx, path, pr.DefaultBranch)
	if errors.Is(err, github.ErrNotFound) {
		// Without the file, nobody but the pull request says what its conditions are.
		msg := fmt.Sprintf("%s\n:x: Nothing was applied, because `%s` does not exist on the default branch (`%s`). "+
			"mu reads the apply conditions, such as `require_approvals`, from there. "+
			"Please merge the configuration file into the default branch first.", muApplyMeta, path, pr.DefaultBranch)
		if err := a.github.CreateIssueComment(ctx, pr.Number, msg); err != nil {
			return err
		}
		return fmt.Errorf("%w: %w", errNoDefaultConfig, err)
	}
	if err != nil {
		return err
	}

	trusted, err := config.Parse(data, config.WithDefaultTerraformVersion(a.defaultTerraformVersion))
	if err == nil {
		err = trusted.Validate()
	}
	if err != nil {
		return fmt.Errorf("%s on the default branch %s: %w", path, pr.DefaultBranch, err)
	}
	cfg.UseApplyOf(trusted)
	return nil
}

// configPathInRepo returns the slash-separated path of the config file relative to the root of the
// repository. It returns an error for a file outside the repository, which no branch has.
func (a *App) configPathInRepo() (string, error) {
	path := a.configPath
	if filepath.IsAbs(path) {
		root, err := filepath.Abs(a.repoDir)
		if err != nil {
			return "", err
		}
		if path, err = filepath.Rel(root, path); err != nil {
			return "", err
		}
	}
	if !filepath.IsLocal(path) {
		return "", fmt.Errorf("%w: %s", errConfigOutsideRepo, a.configPath)
	}
	return filepath.ToSlash(filepath.Clean(path)), nil
}

func (a *App) executeUnlock(ctx context.Context, prNum int, cfg *config.Config, cmd *command.Unlock) error {
	pr, err := a.github.GetPullRequest(ctx, prNum)
	if err != nil {
		return err
	}

	// The changed files are only needed to find the projects when none is named with -p.
	var modifiedFiles []string
	if cmd.Project == "" {
		files, err := a.github.ListFiles(ctx, prNum)
		if err != nil {
			return err
		}
		modifiedFiles = files
	}
	projects := a.findProjectConfigs(cfg, cmd.Project, cmd.Workspace, modifiedFiles)
	if cmd.Project == "" {
		// The pull request can hold locks on projects that its changed files do not match: a project
		// planned with -p for a change under its dir that plan.paths does not match, or one used by
		// mu import or mu state rm. Release those too, so that no lock outlives the pull request.
		projects = a.appendLockedProjects(projects, cfg, cmd.Workspace, pr)
	}
	if len(projects) > 1 && cmd.ForceUnlockID != "" {
		return errInvalidForceUnlock
	}

	for _, project := range projects {
		if len(projects) == 1 && cmd.ForceUnlockID != "" {
			if err := a.tfForceUnlock(ctx, prNum, project, cmd); err != nil {
				return err
			}
		}
		if err := a.unlock(ctx, project.Name, pr); err != nil {
			return err
		}
	}

	if len(projects) > 0 {
		if err := a.github.DeleteArtifacts(ctx, a.matchPlanArtifacts(projects, prNum)); err != nil {
			return err
		}
	}

	// Remove the run lock even when there is no project to unlock, e.g. one left by a cancelled run.
	if err := a.deleteProgressLabel(ctx, prNum); err != nil {
		if !github.IsErrNotFound(err) {
			return err
		}
	}
	return nil
}

// appendLockedProjects appends to projects the projects in cfg, in workspace if it is set,
// whose lock label is on pr and that are not in projects yet.
func (a *App) appendLockedProjects(
	projects config.Projects, cfg *config.Config, workspace string, pr *github.PullRequest,
) config.Projects {
	for _, project := range cfg.Projects {
		if slices.Contains(projects, project) {
			continue
		}
		if workspace != "" && !project.InWorkspace(workspace) {
			continue
		}
		if pr.HasLabel(a.genLockLabel(project.Name)) {
			projects = append(projects, project)
		}
	}
	return projects
}

func (a *App) executeHelp(ctx context.Context, prNum int) error {
	return a.github.CreateIssueComment(ctx, prNum, a.helpMessage())
}
