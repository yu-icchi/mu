package sdk

import (
	"testing"

	githubv3 "github.com/google/go-github/v93/github"
	"github.com/shurcooL/githubv4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewActions(t *testing.T) {
	t.Parallel()
	cli, err := githubv3.NewClient()
	require.NoError(t, err)
	actions := NewActions(cli)
	assert.NotNil(t, actions)
}

func TestNewIssues(t *testing.T) {
	t.Parallel()
	cli, err := githubv3.NewClient()
	require.NoError(t, err)
	issues := NewIssues(cli)
	assert.NotNil(t, issues)
}

func TestNewPullRequests(t *testing.T) {
	t.Parallel()
	cli, err := githubv3.NewClient()
	require.NoError(t, err)
	pullRequests := NewPullRequests(cli)
	assert.NotNil(t, pullRequests)
}

func TestNewRepositories(t *testing.T) {
	t.Parallel()
	cli, err := githubv3.NewClient()
	require.NoError(t, err)
	repositories := NewRepositories(cli)
	assert.NotNil(t, repositories)
}

func TestNewReactions(t *testing.T) {
	t.Parallel()
	cli, err := githubv3.NewClient()
	require.NoError(t, err)
	reactions := NewReactions(cli)
	assert.NotNil(t, reactions)
}

func TestNewGraphQL(t *testing.T) {
	t.Parallel()
	cli := githubv4.NewClient(nil)
	graphQL := NewGraphQL(cli)
	assert.NotNil(t, graphQL)
}
