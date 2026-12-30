// Package git reads the commit that is checked out.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
)

var errNoCommit = errors.New("no commit is checked out")

// Commit is a commit with its parents.
type Commit struct {
	SHA     string
	Parents []string
}

// CheckedOut returns the commit that is checked out in dir.
func CheckedOut(ctx context.Context, dir string) (*Commit, error) {
	// actions/checkout fetches only the commit itself. In such a shallow clone, git rev-parse and
	// git log report no parents, while the commit object still names them. In container jobs the
	// repository can belong to another user, which git refuses without safe.directory.
	cmd := exec.CommandContext(ctx, "git", "-c", "safe.directory=*", "cat-file", "--batch")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader("HEAD\n")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git cat-file: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parseCommit(string(out))
}

// parseCommit parses the output of git cat-file --batch: a line "<sha> commit <size>", the headers
// of the commit, an empty line and the message.
func parseCommit(out string) (*Commit, error) {
	first, rest, _ := strings.Cut(out, "\n")
	fields := strings.Fields(first)
	if len(fields) != 3 || fields[1] != "commit" {
		return nil, fmt.Errorf("%w: %s", errNoCommit, first)
	}
	commit := &Commit{SHA: fields[0]}
	headers, _, _ := strings.Cut(rest, "\n\n")
	for line := range strings.Lines(headers) {
		if parent, ok := strings.CutPrefix(line, "parent "); ok {
			commit.Parents = append(commit.Parents, strings.TrimSpace(parent))
		}
	}
	return commit, nil
}

// BaseOf returns the commit of the base branch that the commit merges with head, the latest commit of
// a pull request. It returns head if that is the commit itself, so that nothing is merged, and "" if
// the commit does not have the code of head.
func (c *Commit) BaseOf(head string) string {
	if c.SHA == head {
		return head
	}
	if c.HasCodeOf(head) {
		for _, parent := range c.Parents {
			if parent != head {
				return parent
			}
		}
	}
	return ""
}

// HasCodeOf reports whether the commit has the code of head, the latest commit of a pull request:
// it is head, or it merges head with the base branch like refs/pull/<number>/merge does.
func (c *Commit) HasCodeOf(head string) bool {
	if c.SHA == head {
		return true
	}
	// A commit with a single parent changes the code of that parent. It is the previous head when
	// a force push removed the last commit of the pull request.
	return len(c.Parents) > 1 && slices.Contains(c.Parents, head)
}
