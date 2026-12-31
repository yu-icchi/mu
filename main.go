package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/yu-icchi/mu/pkg/action"
	"github.com/yu-icchi/mu/pkg/app"
	"github.com/yu-icchi/mu/pkg/encryption"
	"github.com/yu-icchi/mu/pkg/github"
	"github.com/yu-icchi/mu/pkg/mask"
)

const (
	// masksEnv lists the values to mask in the output of Terraform, in the format of tfcmt's
	// TFCMT_MASKS: env:NAME masks the value of the environment variable NAME, and regexp:EXPR
	// masks what the regular expression matches.
	masksEnv = "MU_MASKS"
	// masksSeparatorEnv is the separator of masksEnv, "," by default.
	masksSeparatorEnv = "MU_MASKS_SEPARATOR"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	_, _ = fmt.Fprintf(os.Stdout, "mu (version=%s, commit=%s, date=%s)\n", version, commit, date)

	// When a run is cancelled, GitHub sends SIGINT, SIGTERM 7.5 seconds later, and then kills the
	// process. mu needs all of this time: Terraform has to stop and release the state lock first.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	owner := action.Owner()
	repo := action.Repo()
	// The token can write to the repository, so keep it from Terraform and the pull request's code.
	token := action.TakeInput("github_token")
	if token == "" {
		action.Failed("invalid github_token")
	}
	configPath := action.Input("config_path")
	if configPath == "" {
		action.Failed("invalid config_path")
	}
	uploadArtifactVersion := action.Input("upload_artifact_version")
	uploadArtifactDir := action.Input("upload_artifact_dir")
	defaultTerraformVersion := action.Input("default_terraform_version")
	disableSummaryLog, err := strconv.ParseBool(action.Input("disable_summary_log"))
	if err != nil {
		action.Failed("invalid disable_summary_log")
	}
	planRetentionDays, err := parsePlanRetentionDays(action.Input("plan_retention_days"))
	if err != nil {
		action.Failed(fmt.Sprintf("invalid plan_retention_days: %s", err))
	}
	allowCommands := strings.Split(strings.ToLower(action.Input("allow_commands")), ",")
	emojiReaction := action.Input("emoji_reaction")
	gh, err := github.New(ctx, token, owner, repo)
	if err != nil {
		action.Failed("failed to setup github client")
	}
	planEncryptor, err := newPlanEncryptor()
	if err != nil {
		action.Failed(fmt.Sprintf("invalid %s: %s", app.PlanEncryptionKeyEnv, err))
	}
	masker, err := newMasker()
	if err != nil {
		action.Failed(fmt.Sprintf("invalid %s: %s", masksEnv, err))
	}

	params := &app.Params{
		Github:                  gh,
		ConfigPath:              configPath,
		DefaultTerraformVersion: defaultTerraformVersion,
		UploadArtifactVersion:   uploadArtifactVersion,
		UploadArtifactDir:       uploadArtifactDir,
		AllowCommands:           allowCommands,
		DisableSummaryLog:       disableSummaryLog,
		EmojiReaction:           emojiReaction,
		PlanEncryptor:           planEncryptor,
		Masker:                  masker,
		PlanRetentionDays:       planRetentionDays,
		Release: &app.Release{
			Version: version,
			Commit:  commit,
			Date:    date,
		},
	}
	mu := app.New(params)
	if err := mu.Execute(ctx); err != nil {
		// Errors can carry Terraform output that was not masked on its way up.
		action.Failed(masker.Mask(err.Error()))
	}
}

// newPlanEncryptor returns the encryptor for plan files when app.PlanEncryptionKeyEnv is set,
// and nil otherwise. It removes the key from the environment: Terraform, its providers and the
// code of the pull request run as child processes of mu and would otherwise inherit it.
func newPlanEncryptor() (*encryption.Encryptor, error) {
	key := os.Getenv(app.PlanEncryptionKeyEnv)
	if err := os.Unsetenv(app.PlanEncryptionKeyEnv); err != nil {
		return nil, err
	}
	if key == "" {
		_, _ = fmt.Fprintln(os.Stdout, "plan file encryption: disabled")
		return nil, nil
	}
	_, _ = fmt.Fprintln(os.Stdout, "plan file encryption: enabled")
	return encryption.New(key)
}

// newMasker returns the masker that masksEnv describes, or nil when it is not set.
func newMasker() (*mask.Masker, error) {
	masker, err := mask.Parse(os.Getenv(masksEnv), os.Getenv(masksSeparatorEnv), os.Getenv)
	if err != nil {
		return nil, err
	}
	if masker == nil {
		_, _ = fmt.Fprintln(os.Stdout, "masks: none")
		return nil, nil
	}
	values, patterns := masker.Counts()
	_, _ = fmt.Fprintf(os.Stdout, "masks: %d values, %d regular expressions\n", values, patterns)
	for _, name := range masker.EmptyEnvs() {
		_, _ = fmt.Fprintf(os.Stdout, "masks: %s is empty or not set, so it masks nothing\n", name)
	}
	return masker, nil
}

var errNegativeRetentionDays = errors.New("must not be negative")

// parsePlanRetentionDays parses the number of days to keep plan files. Empty and 0 keep them
// for the repository's artifact retention period; actions/upload-artifact caps the value at
// the longest period the repository allows.
func parsePlanRetentionDays(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	days, err := strconv.Atoi(s)
	if err != nil {
		return 0, err
	}
	if days < 0 {
		return 0, fmt.Errorf("%d: %w", days, errNegativeRetentionDays)
	}
	return days, nil
}
