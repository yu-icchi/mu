package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/yu-icchi/mu/pkg/command"
	"github.com/yu-icchi/mu/pkg/config"
	"github.com/yu-icchi/mu/pkg/encryption"
	"github.com/yu-icchi/mu/pkg/github"
	"github.com/yu-icchi/mu/pkg/log"
	"github.com/yu-icchi/mu/pkg/terraform"
)

type outputApply struct {
	result string
}

func (a *App) tfApply(
	ctx context.Context, pr *github.PullRequest,
	projectCfg *config.Project, artifact *github.Artifact, reviews github.Reviews,
) (out *outputApply, err error) {
	prNum, sha := pr.Number, pr.HeadSHA
	// This comes before everything that sets the status of the project: an earlier mu apply may have
	// applied the plan, and that still counts.
	if artifact == nil {
		const msgTemp = "%s\nThere is no saved plan of the latest commit (%s) for the `%s` project. Please run `mu plan`."
		if err := a.github.CreateIssueComment(ctx, prNum, fmt.Sprintf(msgTemp, muPlanMeta, sha, projectCfg.Name)); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("plan file is not found: %s: %w", projectCfg.Name, errNotFoundPlanFile)
	}

	defer func() {
		rec := recover()
		if err == nil && rec == nil {
			return
		}
		if rec != nil {
			err = fmt.Errorf("%w: %s", errPanicOccurred, rec)
			a.logger.Debug(fmt.Sprintf("apply: %+v", rec))
		}
		if err := a.updateFailureStatus(ctx, sha, projectCfg.Name, command.ApplyType); err != nil {
			a.logger.Error("failed to update status", log.Error(err))
		}
	}()

	if requireApprovals := projectCfg.Apply.GetRequireApprovals(); requireApprovals > 0 {
		if approvals := reviews.Approves(sha); requireApprovals > approvals {
			msg := fmt.Sprintf(":x: At least %d approvals are required before running `mu apply`. "+
				"Only approvals of the latest commit (%s) by people with write access to the repository count. "+
				"The number comes from the configuration file on the default branch.",
				requireApprovals, sha)
			if err := a.github.CreateIssueComment(ctx, prNum, msg); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("not enough approve: require_approvals: %d, count: %d: %w",
				requireApprovals, approvals, errApprovalsRequired)
		}
	}

	if err := a.lock(ctx, projectCfg.Name, prNum, command.ApplyType, projectCfg.LockLabelColor); err != nil {
		return nil, err
	}

	if err := a.updatePendingStatus(ctx, sha, projectCfg.Name, command.ApplyType); err != nil {
		return nil, err
	}

	filename := a.genPlanFilename(projectCfg.Name, projectCfg.Workspace, prNum)
	planFilePath, err := a.downloadPlanFile(ctx, projectCfg.Dir, filename, artifact.ID)
	if err != nil {
		return nil, err
	}
	// The plan file may contain sensitive values, so remove the downloaded archive, the
	// extracted plan file and the decrypted one once this apply finishes, whatever the outcome.
	extractedPath := filepath.Join(projectCfg.Dir, filename)
	defer a.removeFile(planFilePath)
	defer a.removeFile(extractedPath)
	defer a.removeFile(extractedPath + encryption.Ext)
	defer a.removeFile(extractedPath + planInfoExt)
	if err := a.archiver.Decompress(projectCfg.Dir, planFilePath); err != nil {
		return nil, err
	}
	if err := a.checkPlanOfBase(ctx, pr, projectCfg, extractedPath+planInfoExt); err != nil {
		return nil, err
	}
	if err := a.decryptPlanFile(ctx, prNum, projectCfg, extractedPath); err != nil {
		return nil, err
	}

	tf := a.genTerraform(projectCfg)
	if err := tf.Setup(ctx); err != nil {
		return nil, err
	}
	if err := tf.CompareVersion(ctx, projectCfg.Terraform.GetVersion()); err != nil {
		return nil, err
	}

	a.action.StartGroup(fmt.Sprintf("mu init --project %s --workspace %s", projectCfg.Name, projectCfg.Workspace))
	initRet, err := tf.Init(ctx, &terraform.InitParams{
		BackendConfig:     projectCfg.Terraform.GetBackendConfig(),
		BackendConfigPath: projectCfg.Terraform.GetBackendConfigPath(),
	}, terraform.WithStream(os.Stdout))
	_, _ = fmt.Fprintln(os.Stdout)
	a.action.EndGroup()
	if err != nil {
		return nil, err
	}
	if initRet.HasError {
		if !a.disableSummaryLog {
			a.outputInitFailedSummary(projectCfg, initRet.RawLog)
		}
		if err := a.hideApplyResultComments(ctx, prNum); err != nil {
			return nil, err
		}
		if err := a.outputInitFailedResult(ctx, prNum, projectCfg, initRet); err != nil {
			return nil, err
		}
		return nil, errInitFailed
	}
	// Selecting a workspace needs an initialized backend, so it comes after init.
	if err := tf.SwitchWorkspace(ctx, projectCfg.Workspace); err != nil {
		return nil, err
	}

	a.action.StartGroup(fmt.Sprintf("mu apply --project %s --workspace %s", projectCfg.Name, projectCfg.Workspace))
	applyRet, err := tf.Apply(ctx, &terraform.ApplyParams{
		PlanFilePath: filename,
	}, terraform.WithStream(os.Stdout))
	_, _ = fmt.Fprintln(os.Stdout)
	a.action.EndGroup()
	if err != nil {
		return nil, err
	}
	if !a.disableSummaryLog {
		a.outputApplySummary(projectCfg, applyRet.RawLog)
	}
	if err := a.hideApplyResultComments(ctx, prNum); err != nil {
		return nil, err
	}
	if err := a.outputApplyResult(ctx, prNum, projectCfg, applyRet); err != nil {
		return nil, err
	}
	if applyRet.HasError {
		return nil, errApplyFailed
	}

	if err := a.updateSuccessStatus(ctx, sha, projectCfg.Name, command.ApplyType, applyRet); err != nil {
		return nil, err
	}
	return &outputApply{
		result: applyRet.Result,
	}, nil
}

func (a *App) downloadPlanFile(ctx context.Context, dir, filename string, artifactID int64) (_ string, err error) {
	path := filepath.Join(dir, filename+".zip")
	artifactFile, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer func() {
		if cerr := artifactFile.Close(); cerr != nil && err == nil {
			err = cerr
		}
		// Do not leave a partially written archive behind.
		if err != nil {
			a.removeFile(path)
		}
	}()
	if err := a.github.DownloadArtifact(ctx, artifactID, artifactFile); err != nil {
		return "", err
	}
	return path, nil
}

// decryptPlanFile leaves the plan file to apply at path, where the artifact was extracted.
// When plan files are encrypted, it decrypts path+encryption.Ext into path, and refuses a plan
// file that is not encrypted: decrypting proves that the plan file was made with the key and
// not changed since. When they are not, it refuses an encrypted plan file, which Terraform
// cannot read. Each refusal is explained in a comment.
func (a *App) decryptPlanFile(ctx context.Context, prNum int, projectCfg *config.Project, path string) error {
	encryptedPath := path + encryption.Ext
	encrypted, err := fileExists(encryptedPath)
	if err != nil {
		return err
	}

	var msg string
	switch {
	case a.planEncryptor == nil && !encrypted:
		return nil
	case a.planEncryptor == nil:
		msg = fmt.Sprintf(":x: The plan file for the `%s` project is encrypted, but `%s` is not set. "+
			"Set it to the key used by `mu plan`, or run `mu plan` again.", projectCfg.Name, PlanEncryptionKeyEnv)
		err = errPlanFileEncrypted
	case !encrypted:
		msg = fmt.Sprintf(":x: The plan file for the `%s` project is not encrypted, but `%s` is set. "+
			"Please run `mu plan` again.", projectCfg.Name, PlanEncryptionKeyEnv)
		err = errPlanFileNotEncrypted
	default:
		derr := a.planEncryptor.DecryptFile(path, encryptedPath)
		if derr == nil {
			return nil
		}
		msg = fmt.Sprintf(":x: Could not decrypt the plan file for the `%s` project. "+
			"It was encrypted with another key, or changed after `mu plan`. Please run `mu plan` again.", projectCfg.Name)
		err = fmt.Errorf("%w: %s: %w", errDecryptPlanFile, projectCfg.Name, derr)
	}
	// Like the message for a missing plan file, this one is hidden by the next plan.
	if cerr := a.github.CreateIssueComment(ctx, prNum, muPlanMeta+"\n"+msg); cerr != nil {
		return cerr
	}
	return err
}

func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func (a *App) removeFile(path string) {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		a.logger.Warn("failed to remove file", log.String("path", path), log.Error(err))
	}
}

func (a *App) hideApplyResultComments(ctx context.Context, prNum int) error {
	comments, err := a.github.ListPullRequestComments(ctx, prNum)
	if err != nil {
		return err
	}
	for _, comment := range comments {
		if comment.Author.Login != github.ActionBotName {
			continue
		}
		if comment.IsMinimized {
			continue
		}
		if !strings.HasPrefix(comment.Body, muInitMeta) && !strings.HasPrefix(comment.Body, muApplyMeta) {
			continue
		}
		if err := a.github.HideIssueComment(ctx, comment.ID); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) outputApplyResult(
	ctx context.Context, prNum int, cfg *config.Project, out *terraform.Output,
) error {
	if out.HasError {
		return a.outputApplyFailedResult(ctx, prNum, cfg, out)
	}
	return a.outputApplySucceededResult(ctx, prNum, cfg, out)
}

func (a *App) outputApplySucceededResult(
	ctx context.Context, prNum int, cfg *config.Project, out *terraform.Output,
) error {
	comment := a.applySucceededMessage(cfg, out)
	messages := a.splitMessages(comment)
	for _, msg := range messages {
		if err := a.github.CreateIssueComment(ctx, prNum, msg); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) outputApplyFailedResult(
	ctx context.Context, prNum int, cfg *config.Project, out *terraform.Output,
) error {
	comment := a.applyFailedMessage(cfg, out)
	messages := a.splitMessages(comment)
	for _, msg := range messages {
		if err := a.github.CreateIssueComment(ctx, prNum, msg); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) outputApplySummary(cfg *config.Project, log string) {
	summary := new(strings.Builder)
	summary.WriteString("## mu apply\n\n")
	summary.WriteString(fmt.Sprintf("project: `%s` workspace: `%s`\n", cfg.Name, cfg.Workspace))
	summary.WriteString("<details><summary>Show Output</summary>\n")
	summary.WriteString("\n```\n")
	summary.WriteString(log)
	summary.WriteString("\n```\n")
	summary.WriteString("</details>\n")
	_ = a.action.AddStepSummary(summary.String())
}
