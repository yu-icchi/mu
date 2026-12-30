package git

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runGit runs git in dir without the configuration of the machine, and returns its output.
func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

// remote is a repository with the refs GitHub has for pull request #1, which has two commits.
type remote struct {
	dir                  string
	base, previous, head string
	merge                string
}

func newRemote(t *testing.T) *remote {
	t.Helper()
	r := &remote{dir: t.TempDir()}
	runGit(t, r.dir, "init", "-q")
	tree := runGit(t, r.dir, "write-tree")
	commit := func(message string, parents ...string) string {
		args := []string{"commit-tree", tree, "-m", message}
		for _, parent := range parents {
			args = append(args, "-p", parent)
		}
		return runGit(t, r.dir, args...)
	}
	r.base = commit("base")
	r.previous = commit("previous", r.base)
	r.head = commit("head", r.previous)
	r.merge = commit("merge\n\nparent "+strings.Repeat("0", 40), r.base, r.head)
	runGit(t, r.dir, "update-ref", "refs/pull/1/head", r.head)
	runGit(t, r.dir, "update-ref", "refs/pull/1/merge", r.merge)
	return r
}

// checkout checks out ref like actions/checkout does, which fetches a single commit by default.
func (r *remote) checkout(t *testing.T, ref string, fetchArgs ...string) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-q")
	args := append([]string{"fetch", "-q", "--no-tags"}, fetchArgs...)
	runGit(t, dir, append(args, "file://"+r.dir, ref)...)
	runGit(t, dir, "checkout", "-q", "--detach", "FETCH_HEAD")
	return dir
}

func TestCheckedOut(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	merge := &Commit{SHA: r.merge, Parents: []string{r.base, r.head}}
	tests := []struct {
		name   string
		dir    string
		expect *Commit
	}{
		{
			name:   "the merge commit of the pull request, fetched alone",
			dir:    r.checkout(t, "refs/pull/1/merge", "--depth=1"),
			expect: merge,
		},
		{
			name:   "the merge commit of the pull request with its history",
			dir:    r.checkout(t, "refs/pull/1/merge"),
			expect: merge,
		},
		{
			name:   "the latest commit of the pull request",
			dir:    r.checkout(t, "refs/pull/1/head", "--depth=1"),
			expect: &Commit{SHA: r.head, Parents: []string{r.previous}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			commit, err := CheckedOut(context.Background(), tt.dir)
			require.NoError(t, err)
			assert.Equal(t, tt.expect, commit)
		})
	}

	t.Run("not a repository", func(t *testing.T) {
		t.Parallel()
		_, err := CheckedOut(context.Background(), t.TempDir())
		require.ErrorContains(t, err, "not a git repository")
	})

	t.Run("a repository without commits", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		runGit(t, dir, "init", "-q")
		_, err := CheckedOut(context.Background(), dir)
		require.ErrorIs(t, err, errNoCommit)
	})
}

// In a container job, the repository can belong to another user than the one mu runs as.
func TestCheckedOut_otherOwner(t *testing.T) {
	r := newRemote(t)
	dir := r.checkout(t, "refs/pull/1/merge", "--depth=1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")

	cmd := exec.Command("git", "cat-file", "commit", "HEAD")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.Error(t, err)
	require.Contains(t, string(out), "dubious ownership")

	commit, err := CheckedOut(context.Background(), dir)
	require.NoError(t, err)
	assert.Equal(t, r.merge, commit.SHA)
}

func TestCommit_ofPullRequest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		commit *Commit
		// hasCode is whether the commit has the code of head, and base the commit that it merges with it.
		hasCode bool
		base    string
	}{
		{name: "the latest commit", commit: &Commit{SHA: "head", Parents: []string{"previous"}}, hasCode: true, base: "head"},
		{name: "merged into the base branch", commit: &Commit{SHA: "merge", Parents: []string{"base", "head"}}, hasCode: true, base: "base"},
		{name: "the base branch merged into it", commit: &Commit{SHA: "merge", Parents: []string{"head", "base"}}, hasCode: true, base: "base"},
		{
			name:    "the latest commit is a merge itself",
			commit:  &Commit{SHA: "head", Parents: []string{"previous", "earlier base"}},
			hasCode: true, base: "head",
		},
		{name: "the merge of an earlier commit", commit: &Commit{SHA: "merge", Parents: []string{"base", "previous"}}},
		{name: "an earlier commit", commit: &Commit{SHA: "previous", Parents: []string{"base"}}},
		{name: "a commit that a force push removed", commit: &Commit{SHA: "removed", Parents: []string{"head"}}},
		{name: "the first commit of the repository", commit: &Commit{SHA: "root"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.hasCode, tt.commit.HasCodeOf("head"))
			assert.Equal(t, tt.base, tt.commit.BaseOf("head"))
		})
	}
}
