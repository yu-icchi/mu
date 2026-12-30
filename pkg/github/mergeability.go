package github

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	githubv3 "github.com/google/go-github/v93/github"
	"github.com/shurcooL/githubv4"
)

// checkNode is a commit status or a check run of a commit.
type checkNode struct {
	Typename      string `graphql:"__typename"`
	StatusContext struct {
		Context    string
		State      string
		IsRequired bool `graphql:"isRequired(pullRequestNumber: $number)"`
	} `graphql:"... on StatusContext"`
	CheckRun struct {
		Name       string
		Conclusion string
		StartedAt  githubv4.DateTime
		IsRequired bool `graphql:"isRequired(pullRequestNumber: $number)"`
		CheckSuite struct {
			WorkflowRun struct {
				Event    string
				Workflow struct {
					Name string
				}
			}
		}
	} `graphql:"... on CheckRun"`
}

type pageInfo struct {
	EndCursor   githubv4.String
	HasNextPage bool
}

// mergeabilityQuery asks for what can block merging a pull request. Everything in it is visible to
// tokens without admin access: refUpdateRule is the part of the branch protection rule that is.
type mergeabilityQuery struct {
	Repository struct {
		PullRequest struct {
			IsDraft        bool
			Mergeable      string
			ReviewDecision string
			BaseRefName    string
			BaseRef        struct {
				RefUpdateRule struct {
					RequiredStatusCheckContexts    []string
					RequiresConversationResolution bool
				}
			}
			ReviewThreads struct {
				Nodes []struct {
					IsResolved bool
				}
				PageInfo pageInfo
			} `graphql:"reviewThreads(first: 100, after: $threadsCursor)"`
		} `graphql:"pullRequest(number: $number)"`
		Object struct {
			Commit struct {
				StatusCheckRollup struct {
					Contexts struct {
						Nodes    []checkNode
						PageInfo pageInfo
					} `graphql:"contexts(first: 100, after: $checksCursor)"`
				}
			} `graphql:"... on Commit"`
		} `graphql:"object(oid: $sha)"`
	} `graphql:"repository(owner: $repositoryOwner, name: $repositoryName)"`
}

// check is the latest result of a commit status or a check run.
type check struct {
	name      string
	succeeded bool
	required  bool
	startedAt time.Time
}

// isLaterThan reports whether c is a later run than other. One that has not started yet is the latest.
func (c check) isLaterThan(other check) bool {
	if c.startedAt.IsZero() || other.startedAt.IsZero() {
		return c.startedAt.IsZero()
	}
	return c.startedAt.After(other.startedAt)
}

// MergeBlockers returns the reasons why GitHub blocks merging the pull request number, whose merge
// state is "blocked" at the commit sha, or none if it is blocked only because required statuses that
// isOwn reports have not succeeded.
//
// GitHub does not tell the reasons, so this looks for the usual ones: a draft, conflicts, reviews,
// conversations and checks. Others, such as unsigned commits, are a reason that it does not know. It
// reports that there is one only when no status of isOwn explains the state, and misses it otherwise.
// A branch that is behind has a merge state of its own, also when something else blocks it too.
func (g *github) MergeBlockers(
	ctx context.Context, number int, sha string, isOwn func(name string) bool,
) ([]string, error) {
	query, checks, unresolved, err := g.queryMergeability(ctx, number, sha)
	if err != nil {
		return nil, err
	}
	pr := query.Repository.PullRequest
	if pr.IsDraft {
		return []string{"it is a draft"}, nil
	}
	rules, err := g.listBranchRules(ctx, pr.BaseRefName)
	if err != nil {
		return nil, err
	}

	var blockers []string
	if pr.Mergeable != "MERGEABLE" {
		blockers = append(blockers, "it has conflicts with the base branch, or GitHub has not checked that yet")
	}
	switch pr.ReviewDecision {
	case "REVIEW_REQUIRED":
		blockers = append(blockers, "a required review is missing")
	case "CHANGES_REQUESTED":
		blockers = append(blockers, "a reviewer requested changes")
	}
	if unresolved && (pr.BaseRef.RefUpdateRule.RequiresConversationResolution || rules.conversationResolution) {
		blockers = append(blockers, "a conversation is not resolved")
	}

	var blockedByOwn bool
	required := make(map[string]bool)
	for _, name := range slices.Concat(pr.BaseRef.RefUpdateRule.RequiredStatusCheckContexts, rules.checks) {
		required[name] = true
	}
	missing := maps.Clone(required)
	for _, c := range checks {
		delete(missing, c.name)
		if c.succeeded || !c.required && !required[c.name] {
			continue
		}
		if isOwn(c.name) {
			blockedByOwn = true
			continue
		}
		blockers = append(blockers, fmt.Sprintf("the required check `%s` has not succeeded", c.name))
	}
	for name := range missing {
		if isOwn(name) {
			blockedByOwn = true
			continue
		}
		blockers = append(blockers, fmt.Sprintf("the required check `%s` has not been reported", name))
	}
	if len(blockers) == 0 && !blockedByOwn {
		return []string{"GitHub blocks it for a reason that mu cannot see"}, nil
	}
	slices.Sort(blockers)
	return slices.Compact(blockers), nil
}

// queryMergeability returns the answer to mergeabilityQuery, the latest results of all checks at the
// commit sha, and whether there is a review conversation that is not resolved.
func (g *github) queryMergeability(
	ctx context.Context, number int, sha string,
) (query *mergeabilityQuery, checks map[string]check, unresolved bool, err error) {
	variables := map[string]any{
		"repositoryOwner": githubv4.String(g.owner),
		"repositoryName":  githubv4.String(g.repo),
		"number":          githubv4.Int(number), // #nosec G115
		"sha":             githubv4.GitObjectID(sha),
		"threadsCursor":   (*githubv4.String)(nil), // Null after argument to get first page.
		"checksCursor":    (*githubv4.String)(nil),
	}
	// An empty page has no cursor. Keep the last one then, so that a list that is complete does not
	// start over while the other one goes on.
	next := func(cursor string, page pageInfo) {
		if page.EndCursor != "" {
			variables[cursor] = githubv4.NewString(page.EndCursor)
		}
	}
	checks = make(map[string]check)
	for {
		query = &mergeabilityQuery{}
		if err := g.graphQL.Query(ctx, query, variables); err != nil {
			return nil, nil, false, err
		}
		threads := query.Repository.PullRequest.ReviewThreads
		for _, thread := range threads.Nodes {
			unresolved = unresolved || !thread.IsResolved
		}
		contexts := query.Repository.Object.Commit.StatusCheckRollup.Contexts
		for _, node := range contexts.Nodes {
			key, c := node.check()
			// Running a job again adds a check run and keeps the earlier one.
			if earlier, ok := checks[key]; !ok || c.isLaterThan(earlier) {
				checks[key] = c
			}
		}
		if !threads.PageInfo.HasNextPage && !contexts.PageInfo.HasNextPage {
			return query, checks, unresolved, nil
		}
		next("threadsCursor", threads.PageInfo)
		next("checksCursor", contexts.PageInfo)
	}
}

// check returns the result of n, and a key that it shares with earlier runs of the same check.
func (n *checkNode) check() (string, check) {
	if n.Typename == "StatusContext" {
		return "status/" + n.StatusContext.Context, check{
			name:      n.StatusContext.Context,
			succeeded: n.StatusContext.State == "SUCCESS",
			required:  n.StatusContext.IsRequired,
		}
	}
	run := n.CheckRun.CheckSuite.WorkflowRun
	return fmt.Sprintf("run/%s/%s/%s", run.Workflow.Name, run.Event, n.CheckRun.Name), check{
		name: n.CheckRun.Name,
		// There is no conclusion before the run has completed.
		succeeded: slices.Contains([]string{"SUCCESS", "NEUTRAL", "SKIPPED"}, n.CheckRun.Conclusion),
		required:  n.CheckRun.IsRequired,
		startedAt: n.CheckRun.StartedAt.Time,
	}
}

// branchRules are the rules of the rulesets that apply to a branch. Rulesets are not a part of the
// branch protection rule that mergeabilityQuery asks for.
type branchRules struct {
	checks                 []string
	conversationResolution bool
}

func (g *github) listBranchRules(ctx context.Context, branch string) (*branchRules, error) {
	rules := &branchRules{}
	opts := &githubv3.ListOptions{PerPage: 100}
	for {
		page, resp, err := g.repositories.ListRulesForBranch(ctx, g.owner, g.repo, branch, opts)
		if err != nil {
			return nil, err
		}
		for _, rule := range page.RequiredStatusChecks {
			for _, c := range rule.Parameters.RequiredStatusChecks {
				rules.checks = append(rules.checks, c.Context)
			}
		}
		for _, rule := range page.PullRequest {
			rules.conversationResolution = rules.conversationResolution || rule.Parameters.RequiredReviewThreadResolution
		}
		if resp.NextPage == 0 {
			return rules, nil
		}
		opts = &githubv3.ListOptions{Page: resp.NextPage, PerPage: 100}
	}
}

// SucceededStatuses returns the names of the commit statuses of the commit sha whose latest state is
// success.
func (g *github) SucceededStatuses(ctx context.Context, sha string) (map[string]bool, error) {
	succeeded := make(map[string]bool)
	opts := &githubv3.ListOptions{PerPage: 100}
	for {
		combined, resp, err := g.repositories.GetCombinedStatus(ctx, g.owner, g.repo, sha, opts)
		if err != nil {
			return nil, err
		}
		for _, status := range combined.Statuses {
			if status.GetState() == Status(SuccessStatus).String() {
				succeeded[status.GetContext()] = true
			}
		}
		if resp.NextPage == 0 {
			return succeeded, nil
		}
		opts = &githubv3.ListOptions{Page: resp.NextPage, PerPage: 100}
	}
}
