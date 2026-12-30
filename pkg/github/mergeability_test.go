package github

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	githubv3 "github.com/google/go-github/v93/github"
	"github.com/shurcooL/githubv4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// newTestGraphQL returns a real GraphQL client whose requests are answered with pages, one after the
// other. requests has the variables of each request.
func newTestGraphQL(t *testing.T, pages ...string) (client *githubv4.Client, requests *[]map[string]any) {
	t.Helper()
	requests = new([]map[string]any)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		var request struct{ Variables map[string]any }
		assert.NoError(t, json.Unmarshal(body, &request))
		*requests = append(*requests, request.Variables)
		if !assert.LessOrEqual(t, len(*requests), len(pages)) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, pages[len(*requests)-1])
	}))
	t.Cleanup(server.Close)
	return githubv4.NewEnterpriseClient(server.URL, nil), requests
}

// mergeability is the part of an answer to mergeabilityQuery that a test sets.
type mergeability struct {
	draft          bool
	conflicts      bool
	reviewDecision string
	// protection is the refUpdateRule of the base branch.
	protection string
	threads    string
	checks     string
	// threadsPage and checksPage are the pageInfo of each.
	threadsPage, checksPage string
}

func (m mergeability) page() string {
	or := func(s, other string) string {
		if s == "" {
			return other
		}
		return s
	}
	mergeable := "MERGEABLE"
	if m.conflicts {
		mergeable = "CONFLICTING"
	}
	const lastPage = `{"endCursor": null, "hasNextPage": false}`
	return strings.NewReplacer(
		"$draft", map[bool]string{true: "true", false: "false"}[m.draft],
		"$mergeable", mergeable,
		"$reviewDecision", or(m.reviewDecision, "null"),
		"$protection", or(m.protection, "null"),
		"$threadsPage", or(m.threadsPage, lastPage),
		"$checksPage", or(m.checksPage, lastPage),
		"$threads", m.threads,
		"$checks", m.checks,
	).Replace(`{"data": {"repository": {
		"pullRequest": {
			"isDraft": $draft, "mergeable": "$mergeable", "reviewDecision": $reviewDecision, "baseRefName": "main",
			"baseRef": {"refUpdateRule": $protection},
			"reviewThreads": {"nodes": [$threads], "pageInfo": $threadsPage}
		},
		"object": {"statusCheckRollup": {"contexts": {"nodes": [$checks], "pageInfo": $checksPage}}}
	}}}`)
}

func statusNode(name, state string, required bool) string {
	b, _ := json.Marshal(map[string]any{
		"__typename": "StatusContext", "context": name, "state": state, "isRequired": required,
	})
	return string(b)
}

// runNode returns a check run. An empty conclusion or startedAt is null.
func runNode(name, conclusion, startedAt string, required bool) string {
	node := map[string]any{
		"__typename": "CheckRun", "name": name, "conclusion": nil, "startedAt": nil, "isRequired": required,
		"checkSuite": map[string]any{"workflowRun": nil},
	}
	if conclusion != "" {
		node["conclusion"] = conclusion
	}
	if startedAt != "" {
		node["startedAt"] = startedAt
	}
	b, _ := json.Marshal(node)
	return string(b)
}

func TestGithub_MergeBlockers(t *testing.T) {
	t.Parallel()
	const (
		nine, ten    = "2026-12-30T09:00:00Z", "2026-12-30T10:00:00Z"
		requireOwn   = `{"requiredStatusCheckContexts": ["mu/apply"], "requiresConversationResolution": false}`
		requireTest  = `{"requiredStatusCheckContexts": ["mu/apply", "test"], "requiresConversationResolution": false}`
		requireTalks = `{"requiredStatusCheckContexts": ["mu/apply"], "requiresConversationResolution": true}`
	)
	own := statusNode("mu/apply", "PENDING", true)
	unknown := []string{"GitHub blocks it for a reason that mu cannot see"}
	// rules are those of a ruleset.
	rules := func(conversations bool, checks ...string) *githubv3.BranchRules {
		required := make([]*githubv3.RuleStatusCheck, 0, len(checks))
		for _, name := range checks {
			required = append(required, &githubv3.RuleStatusCheck{Context: name})
		}
		return &githubv3.BranchRules{
			RequiredStatusChecks: []*githubv3.RequiredStatusChecksBranchRule{{
				Parameters: githubv3.RequiredStatusChecksRuleParameters{RequiredStatusChecks: required},
			}},
			PullRequest: []*githubv3.PullRequestBranchRule{{
				Parameters: githubv3.PullRequestRuleParameters{RequiredReviewThreadResolution: conversations},
			}},
		}
	}
	tests := []struct {
		name   string
		answer mergeability
		rules  *githubv3.BranchRules
		expect []string
	}{
		{name: "only the own status is pending", answer: mergeability{protection: requireOwn, checks: own}},
		{name: "the own status is not reported yet", answer: mergeability{protection: requireOwn}},
		{name: "the own status is required by a ruleset", rules: rules(false, "mu/apply")},
		{
			name:   "everything else has succeeded",
			answer: mergeability{protection: requireTest, reviewDecision: `"APPROVED"`, checks: own + "," + runNode("test", "SUCCESS", ten, true)},
		},
		{
			name:   "skipped and neutral checks count as succeeded",
			answer: mergeability{protection: requireOwn, checks: runNode("a", "SKIPPED", ten, true) + "," + runNode("b", "NEUTRAL", ten, true)},
		},
		{
			name:   "a check that is not required fails",
			answer: mergeability{protection: requireOwn, checks: own + "," + runNode("lint", "FAILURE", ten, false)},
		},
		{
			name:   "a draft",
			answer: mergeability{draft: true, protection: requireOwn, checks: own},
			expect: []string{"it is a draft"},
		},
		{
			name:   "conflicts",
			answer: mergeability{conflicts: true, protection: requireOwn},
			expect: []string{"it has conflicts with the base branch, or GitHub has not checked that yet"},
		},
		{
			name:   "a missing review and a running check",
			answer: mergeability{reviewDecision: `"REVIEW_REQUIRED"`, protection: requireTest, checks: own + "," + runNode("test", "", ten, true)},
			expect: []string{"a required review is missing", "the required check `test` has not succeeded"},
		},
		{
			name:   "requested changes",
			answer: mergeability{reviewDecision: `"CHANGES_REQUESTED"`, protection: requireOwn},
			expect: []string{"a reviewer requested changes"},
		},
		{
			name:   "a required check that is not reported",
			answer: mergeability{protection: requireTest, checks: own},
			expect: []string{"the required check `test` has not been reported"},
		},
		{
			name:   "a check that a ruleset requires is not reported",
			answer: mergeability{checks: own},
			rules:  rules(false, "mu/apply", "scan"),
			expect: []string{"the required check `scan` has not been reported"},
		},
		{
			// Only GitHub knows the names of the jobs in a workflow that a ruleset requires.
			name:   "a job of a required workflow fails",
			answer: mergeability{protection: requireOwn, checks: own + "," + runNode("org-scan", "FAILURE", ten, true)},
			expect: []string{"the required check `org-scan` has not succeeded"},
		},
		{
			name:   "a commit status of another tool fails",
			answer: mergeability{protection: requireOwn, checks: own + "," + statusNode("ci/other", "FAILURE", true)},
			expect: []string{"the required check `ci/other` has not succeeded"},
		},
		{
			name: "a check that succeeds when it runs again",
			answer: mergeability{
				protection: requireTest, checks: runNode("test", "SUCCESS", ten, true) + "," + runNode("test", "FAILURE", nine, true),
			},
		},
		{
			name: "a check that fails when it runs again",
			answer: mergeability{
				protection: requireTest, checks: runNode("test", "SUCCESS", nine, true) + "," + runNode("test", "FAILURE", ten, true),
			},
			expect: []string{"the required check `test` has not succeeded"},
		},
		{
			name: "a check that waits to run again",
			answer: mergeability{
				protection: requireTest, checks: runNode("test", "", "", true) + "," + runNode("test", "SUCCESS", nine, true),
			},
			expect: []string{"the required check `test` has not succeeded"},
		},
		{
			name: "a check that waits to run again, listed last",
			answer: mergeability{
				protection: requireTest, checks: runNode("test", "SUCCESS", nine, true) + "," + runNode("test", "", "", true),
			},
			expect: []string{"the required check `test` has not succeeded"},
		},
		{
			name:   "an open conversation",
			answer: mergeability{protection: requireTalks, threads: `{"isResolved": true}, {"isResolved": false}`},
			expect: []string{"a conversation is not resolved"},
		},
		{
			name:   "an open conversation that a ruleset does not allow",
			answer: mergeability{threads: `{"isResolved": false}`},
			rules:  rules(true, "mu/apply"),
			expect: []string{"a conversation is not resolved"},
		},
		{
			name:   "an open conversation that does not matter",
			answer: mergeability{protection: requireOwn, threads: `{"isResolved": false}`},
		},
		{name: "a reason that is not known", answer: mergeability{checks: statusNode("mu/apply", "PENDING", false)}, expect: unknown},
		{
			name:   "a reason that is not known after mu apply",
			answer: mergeability{protection: requireOwn, checks: statusNode("mu/apply", "SUCCESS", true)},
			expect: unknown,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := newMock(gomock.NewController(t))
			ctx := context.Background()
			gh, ok := newTestGithub(m).(*github)
			require.True(t, ok)
			var requests *[]map[string]any
			gh.graphQL, requests = newTestGraphQL(t, tt.answer.page())
			if tt.rules == nil {
				tt.rules = &githubv3.BranchRules{}
			}
			m.repositories.EXPECT().ListRulesForBranch(ctx, "test-owner", "test-repo", "main", gomock.Any()).
				Return(tt.rules, &githubv3.Response{}, nil).MaxTimes(1)

			blockers, err := gh.MergeBlockers(ctx, 1, "test-sha", func(name string) bool { return name == "mu/apply" })
			require.NoError(t, err)
			assert.Equal(t, tt.expect, blockers)
			require.Len(t, *requests, 1)
			assert.Equal(t, "test-sha", (*requests)[0]["sha"])
		})
	}

	t.Run("next pages", func(t *testing.T) {
		t.Parallel()
		m := newMock(gomock.NewController(t))
		ctx := context.Background()
		gh, ok := newTestGithub(m).(*github)
		require.True(t, ok)
		var requests *[]map[string]any
		// The conversations are complete after the first page, and the checks after the third.
		gh.graphQL, requests = newTestGraphQL(t,
			mergeability{
				protection: requireTalks,
				threads:    `{"isResolved": false}`, threadsPage: `{"endCursor": "t1", "hasNextPage": false}`,
				checks: own, checksPage: `{"endCursor": "c1", "hasNextPage": true}`,
			}.page(),
			mergeability{
				protection: requireTalks,
				checks:     runNode("a", "FAILURE", ten, true), checksPage: `{"endCursor": "c2", "hasNextPage": true}`,
			}.page(),
			mergeability{protection: requireTalks, checks: runNode("b", "FAILURE", ten, true)}.page(),
		)
		gomock.InOrder(
			m.repositories.EXPECT().ListRulesForBranch(ctx, "test-owner", "test-repo", "main", &githubv3.ListOptions{PerPage: 100}).
				Return(&githubv3.BranchRules{}, &githubv3.Response{NextPage: 2}, nil),
			m.repositories.EXPECT().ListRulesForBranch(ctx, "test-owner", "test-repo", "main", &githubv3.ListOptions{Page: 2, PerPage: 100}).
				Return(rules(false, "c"), &githubv3.Response{}, nil),
		)

		blockers, err := gh.MergeBlockers(ctx, 1, "test-sha", func(name string) bool { return name == "mu/apply" })
		require.NoError(t, err)
		assert.Equal(t, []string{
			"a conversation is not resolved",
			"the required check `a` has not succeeded",
			"the required check `b` has not succeeded",
			"the required check `c` has not been reported",
		}, blockers)
		var cursors [][]any
		for _, request := range *requests {
			cursors = append(cursors, []any{request["threadsCursor"], request["checksCursor"]})
		}
		assert.Equal(t, [][]any{{nil, nil}, {"t1", "c1"}, {"t1", "c2"}}, cursors)
	})

	t.Run("no access to the checks", func(t *testing.T) {
		t.Parallel()
		gh, ok := newTestGithub(newMock(gomock.NewController(t))).(*github)
		require.True(t, ok)
		gh.graphQL, _ = newTestGraphQL(t, `{"data": null, "errors": [{"message": "Resource not accessible by integration"}]}`)

		_, err := gh.MergeBlockers(context.Background(), 1, "test-sha", func(string) bool { return true })
		require.ErrorContains(t, err, "Resource not accessible by integration")
	})

	t.Run("the rules cannot be read", func(t *testing.T) {
		t.Parallel()
		m := newMock(gomock.NewController(t))
		gh, ok := newTestGithub(m).(*github)
		require.True(t, ok)
		gh.graphQL, _ = newTestGraphQL(t, mergeability{protection: requireOwn}.page())
		m.repositories.EXPECT().ListRulesForBranch(gomock.Any(), "test-owner", "test-repo", "main", gomock.Any()).
			Return(nil, nil, assert.AnError)

		_, err := gh.MergeBlockers(context.Background(), 1, "test-sha", func(string) bool { return true })
		require.ErrorIs(t, err, assert.AnError)
	})
}

func TestGithub_SucceededStatuses(t *testing.T) {
	t.Parallel()
	status := func(name, state string) *githubv3.RepoStatus {
		return &githubv3.RepoStatus{Context: new(name), State: new(state)}
	}
	m := newMock(gomock.NewController(t))
	ctx := context.Background()
	gomock.InOrder(
		m.repositories.EXPECT().GetCombinedStatus(ctx, "test-owner", "test-repo", "test-sha", &githubv3.ListOptions{PerPage: 100}).
			Return(&githubv3.CombinedStatus{Statuses: []*githubv3.RepoStatus{
				status("mu/apply: prod", "success"), status("mu/apply: dev", "pending"),
			}}, &githubv3.Response{NextPage: 2}, nil),
		m.repositories.EXPECT().GetCombinedStatus(ctx, "test-owner", "test-repo", "test-sha", &githubv3.ListOptions{Page: 2, PerPage: 100}).
			Return(&githubv3.CombinedStatus{Statuses: []*githubv3.RepoStatus{
				status("mu/apply: staging", "success"), status("test", "failure"),
			}}, &githubv3.Response{}, nil),
		m.repositories.EXPECT().GetCombinedStatus(ctx, "test-owner", "test-repo", "test-sha", gomock.Any()).
			Return(nil, nil, assert.AnError),
	)
	gh := newTestGithub(m)

	succeeded, err := gh.SucceededStatuses(ctx, "test-sha")
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"mu/apply: prod": true, "mu/apply: staging": true}, succeeded)

	_, err = gh.SucceededStatuses(ctx, "test-sha")
	require.ErrorIs(t, err, assert.AnError)
}
