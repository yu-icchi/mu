package action

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
)

func Input(name string) string {
	return os.Getenv(inputEnv(name))
}

// TakeInput returns the input name, like Input, and removes it from the environment, so that
// the child processes of mu, such as Terraform and the code of the pull request it runs, do
// not inherit it. Use it for secrets such as tokens.
func TakeInput(name string) string {
	env := inputEnv(name)
	value := os.Getenv(env)
	_ = os.Unsetenv(env)
	return value
}

func inputEnv(name string) string {
	const prefix = "INPUT_"
	name = strings.ToUpper(name)
	name = strings.ReplaceAll(name, " ", "_")
	return prefix + name
}

func Failed(msg string) {
	const failure = 1
	_, _ = fmt.Fprintf(os.Stderr, "::error::%s\n", escapeData(msg))
	os.Exit(failure)
}

// escapeData escapes the message of a workflow command, which otherwise ends at its first newline.
func escapeData(msg string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(msg)
}

func Repo() string {
	repo := os.Getenv("GITHUB_REPOSITORY")
	repo, _ = strings.CutPrefix(repo, Owner()+"/")
	return repo
}

func Owner() string {
	return os.Getenv("GITHUB_REPOSITORY_OWNER")
}

func RunURL() string {
	repo := os.Getenv("GITHUB_REPOSITORY")
	id := os.Getenv("GITHUB_RUN_ID")
	if repo == "" || id == "" {
		return ""
	}
	return fmt.Sprintf("https://github.com/%s/actions/runs/%s", repo, id)
}

func LabelURL(label string) string {
	repo := os.Getenv("GITHUB_REPOSITORY")
	if repo == "" || label == "" {
		return ""
	}
	return fmt.Sprintf("https://github.com/%s/labels/%s", repo, label)
}

type Action struct {
	stdout            io.Writer
	outputLocker      sync.Mutex
	stepSummaryLocker sync.Mutex
}

func New(stdout io.Writer) *Action {
	return &Action{
		stdout:            stdout,
		outputLocker:      sync.Mutex{},
		stepSummaryLocker: sync.Mutex{},
	}
}

func (a *Action) Output(key, value string) error {
	const envOutput = "GITHUB_OUTPUT"
	path := os.Getenv(envOutput)
	if path == "" {
		return nil
	}
	a.outputLocker.Lock()
	defer a.outputLocker.Unlock()
	return a.writeFile(path, fmt.Sprintf("%s=%s\n", key, value))
}

func (a *Action) AddStepSummary(msg string) error {
	const envStepSummary = "GITHUB_STEP_SUMMARY"
	path := os.Getenv(envStepSummary)
	if path == "" {
		return nil
	}
	a.stepSummaryLocker.Lock()
	defer a.stepSummaryLocker.Unlock()
	return a.writeFile(path, strings.TrimSuffix(msg, "\n")+"\n")
}

func (a *Action) writeFile(path, msg string) error {
	// #nosec G703 -- path comes from GITHUB_OUTPUT or GITHUB_STEP_SUMMARY, which the Actions runner sets.
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer func() {
		_ = file.Close()
	}()
	_, err = file.WriteString(msg)
	return err
}

func (a *Action) Group(title, body string) {
	a.StartGroup(title)
	_, _ = fmt.Fprintln(a.stdout, body)
	a.EndGroup()
}

func (a *Action) StartGroup(title string) {
	_, _ = fmt.Fprintf(a.stdout, "::group::%s\n", title)
}

func (a *Action) EndGroup() {
	_, _ = fmt.Fprintln(a.stdout, "::endgroup::")
}
