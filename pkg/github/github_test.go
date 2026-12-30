package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	githubv3 "github.com/google/go-github/v93/github"
	"github.com/shurcooL/githubv4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/yu-icchi/mu/pkg/github/sdk"
	sdkmock "github.com/yu-icchi/mu/pkg/github/sdk/mock"
)

type mock struct {
	client            *http.Client
	actions           *sdkmock.MockActions
	issues            *sdkmock.MockIssues
	pullRequest       *sdkmock.MockPullRequests
	repositories      *sdkmock.MockRepositories
	reactions         *sdkmock.MockReactions
	graphQL           *sdkmock.MockGraphQL
	artifactServerURL string
}

func newMock(ctrl *gomock.Controller) *mock {
	return &mock{
		actions:      sdkmock.NewMockActions(ctrl),
		issues:       sdkmock.NewMockIssues(ctrl),
		pullRequest:  sdkmock.NewMockPullRequests(ctrl),
		repositories: sdkmock.NewMockRepositories(ctrl),
		reactions:    sdkmock.NewMockReactions(ctrl),
		graphQL:      sdkmock.NewMockGraphQL(ctrl),
	}
}

func newTestGithub(mock *mock) Github {
	return &github{
		cli:          mock.client,
		actions:      mock.actions,
		issues:       mock.issues,
		pullRequests: mock.pullRequest,
		repositories: mock.repositories,
		reactions:    mock.reactions,
		graphQL:      mock.graphQL,
		owner:        "test-owner",
		repo:         "test-repo",
	}
}

type prepare func(ctx context.Context, m *mock, t *testing.T)

func TestNew(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	token := "token"
	owner := "owner"
	repo := "repo"
	gh, err := New(ctx, token, owner, repo)
	require.NotNil(t, gh)
	require.NoError(t, err)
}

func TestGithub_CreateIssueComment(t *testing.T) {
	t.Parallel()
	type args struct {
		number int
		body   string
	}
	tests := []struct {
		name    string
		args    args
		prepare prepare
		expect  error
	}{
		{
			name: "success",
			args: args{
				number: 1,
				body:   "message",
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.issues.EXPECT().CreateComment(ctx, "test-owner", "test-repo", 1, githubv3.IssueCommentRequest{
					Body: "message",
				}).Return(&githubv3.IssueComment{}, &githubv3.Response{}, nil)
			},
			expect: nil,
		},
		{
			name: "failure",
			args: args{
				number: 1,
				body:   "message",
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.issues.EXPECT().CreateComment(ctx, "test-owner", "test-repo", 1, githubv3.IssueCommentRequest{
					Body: "message",
				}).Return(nil, nil, assert.AnError)
			},
			expect: assert.AnError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			m := newMock(ctrl)
			ctx := context.Background()
			tt.prepare(ctx, m, t)
			gh := newTestGithub(m)
			err := gh.CreateIssueComment(ctx, tt.args.number, tt.args.body)
			require.ErrorIs(t, err, tt.expect)
		})
	}
}

func TestGithub_HideIssueComment(t *testing.T) {
	t.Parallel()
	type args struct {
		nodeID string
	}
	tests := []struct {
		name    string
		args    args
		prepare prepare
		expect  error
	}{
		{
			name: "success",
			args: args{
				nodeID: "test-node-id",
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.graphQL.EXPECT().Mutate(ctx, &struct {
					MinimizeComment struct {
						MinimizedComment struct {
							IsMinimized       githubv4.Boolean
							MinimizedReason   githubv4.String
							ViewerCanMinimize githubv4.Boolean
						}
					} `graphql:"minimizeComment(input:$input)"`
				}{}, githubv4.MinimizeCommentInput{
					Classifier: githubv4.ReportedContentClassifiersOutdated,
					SubjectID:  "test-node-id",
				}, nil).Return(nil)
			},
			expect: nil,
		},
		{
			name: "failure",
			args: args{
				nodeID: "test-node-id",
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.graphQL.EXPECT().Mutate(ctx, &struct {
					MinimizeComment struct {
						MinimizedComment struct {
							IsMinimized       githubv4.Boolean
							MinimizedReason   githubv4.String
							ViewerCanMinimize githubv4.Boolean
						}
					} `graphql:"minimizeComment(input:$input)"`
				}{}, githubv4.MinimizeCommentInput{
					Classifier: githubv4.ReportedContentClassifiersOutdated,
					SubjectID:  "test-node-id",
				}, nil).Return(assert.AnError)
			},
			expect: assert.AnError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			m := newMock(ctrl)
			ctx := context.Background()
			tt.prepare(ctx, m, t)
			gh := newTestGithub(m)
			err := gh.HideIssueComment(ctx, tt.args.nodeID)
			require.ErrorIs(t, err, tt.expect)
		})
	}
}

func TestGithub_CreateIssueCommentReaction(t *testing.T) {
	t.Parallel()
	type args struct {
		commentID int64
		content   string
	}
	tests := []struct {
		name    string
		args    args
		prepare prepare
		expect  error
	}{
		{
			name: "success",
			args: args{
				commentID: 1,
				content:   "+1",
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.reactions.EXPECT().CreateIssueCommentReaction(ctx, "test-owner", "test-repo", int64(1), "+1").Return(&githubv3.Reaction{}, &githubv3.Response{}, nil)
			},
			expect: nil,
		},
		{
			name: "failure",
			args: args{
				commentID: 1,
				content:   "+1",
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.reactions.EXPECT().CreateIssueCommentReaction(ctx, "test-owner", "test-repo", int64(1), "+1").Return(nil, nil, assert.AnError)
			},
			expect: assert.AnError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			m := newMock(ctrl)
			ctx := context.Background()
			tt.prepare(ctx, m, t)
			gh := newTestGithub(m)
			err := gh.CreateIssueCommentReaction(ctx, tt.args.commentID, tt.args.content)
			require.ErrorIs(t, err, tt.expect)
		})
	}
}

func TestGithub_CreateLabel(t *testing.T) {
	t.Parallel()
	type args struct {
		name        string
		description string
		color       string
	}
	tests := []struct {
		name    string
		args    args
		prepare prepare
		expect  error
	}{
		{
			name: "success",
			args: args{
				name:        "test-name",
				description: "test-description",
				color:       "test-color",
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.issues.EXPECT().CreateLabel(ctx, "test-owner", "test-repo", githubv3.CreateIssueLabelRequest{
					Name:        "test-name",
					Description: new("test-description"),
					Color:       new("test-color"),
				}).Return(&githubv3.Label{}, &githubv3.Response{}, nil)
			},
			expect: nil,
		},
		{
			name: "failure",
			args: args{
				name:        "test-name",
				description: "test-description",
				color:       "test-color",
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.issues.EXPECT().CreateLabel(ctx, "test-owner", "test-repo", githubv3.CreateIssueLabelRequest{
					Name:        "test-name",
					Description: new("test-description"),
					Color:       new("test-color"),
				}).Return(nil, nil, assert.AnError)
			},
			expect: assert.AnError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			m := newMock(ctrl)
			ctx := context.Background()
			tt.prepare(ctx, m, t)
			gh := newTestGithub(m)
			err := gh.CreateLabel(ctx, tt.args.name, tt.args.description, tt.args.color)
			require.ErrorIs(t, err, tt.expect)
		})
	}
}

func TestGithub_DeleteLabel(t *testing.T) {
	t.Parallel()
	type args struct {
		label string
	}
	tests := []struct {
		name    string
		args    args
		prepare prepare
		expect  error
	}{
		{
			name: "success",
			args: args{
				label: "test-label",
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.issues.EXPECT().DeleteLabel(ctx, "test-owner", "test-repo", "test-label").Return(&githubv3.Response{}, nil)
			},
			expect: nil,
		},
		{
			name: "failure",
			args: args{
				label: "test-label",
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.issues.EXPECT().DeleteLabel(ctx, "test-owner", "test-repo", "test-label").Return(nil, assert.AnError)
			},
			expect: assert.AnError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			m := newMock(ctrl)
			ctx := context.Background()
			tt.prepare(ctx, m, t)
			gh := newTestGithub(m)
			err := gh.DeleteLabel(ctx, tt.args.label)
			require.ErrorIs(t, err, tt.expect)
		})
	}
}

func TestGithub_GetLabel(t *testing.T) {
	t.Parallel()
	type args struct {
		label string
	}
	tests := []struct {
		name      string
		args      args
		prepare   prepare
		expect    *Label
		expectErr error
	}{
		{
			name: "success",
			args: args{
				label: "test-label",
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.issues.EXPECT().GetLabel(ctx, "test-owner", "test-repo", "test-label").Return(&githubv3.Label{
					Name:        "test-name",
					Description: new("test-description"),
				}, &githubv3.Response{}, nil)
			},
			expect: &Label{
				Name:        "test-name",
				Description: "test-description",
			},
			expectErr: nil,
		},
		{
			name: "failure",
			args: args{
				label: "test-label",
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.issues.EXPECT().GetLabel(ctx, "test-owner", "test-repo", "test-label").Return(nil, nil, assert.AnError)
			},
			expect:    nil,
			expectErr: assert.AnError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			m := newMock(ctrl)
			ctx := context.Background()
			tt.prepare(ctx, m, t)
			gh := newTestGithub(m)
			label, err := gh.GetLabel(ctx, tt.args.label)
			require.ErrorIs(t, err, tt.expectErr)
			require.Equal(t, tt.expect, label)
		})
	}
}

func TestGithub_ListReviews(t *testing.T) {
	t.Parallel()
	// respond answers a GraphQL query with a reviews page, as the API would.
	respond := func(t *testing.T, cursor *githubv4.String, page string) func(context.Context, any, map[string]any) error {
		t.Helper()
		return func(_ context.Context, query any, variables map[string]any) error {
			assert.Equal(t, githubv4.String("test-owner"), variables["repositoryOwner"])
			assert.Equal(t, githubv4.String("test-repo"), variables["repositoryName"])
			assert.Equal(t, githubv4.Int(1), variables["number"])
			assert.Equal(t, cursor, variables["reviewsCursor"])
			return json.Unmarshal([]byte(page), query)
		}
	}
	at := func(hour int) time.Time {
		return time.Date(2026, 12, 10, hour, 0, 0, 0, time.UTC)
	}
	tests := []struct {
		name      string
		prepare   prepare
		expect    Reviews
		expectErr error
	}{
		{
			name: "success: sorted by submission, with write access and commits",
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.graphQL.EXPECT().Query(ctx, gomock.Any(), gomock.Any()).DoAndReturn(respond(t, nil, `{
					"repository": {"pullRequest": {"reviews": {
						"nodes": [
							{"author": {"login": "bob"}, "state": "APPROVED", "authorCanPushToRepository": true,
							 "commit": {"oid": "head"}, "submittedAt": "2026-12-10T12:00:00Z"},
							{"author": {"login": "stranger"}, "state": "APPROVED", "authorCanPushToRepository": false,
							 "commit": {"oid": "head"}, "submittedAt": "2026-12-10T10:00:00Z"},
							{"author": null, "state": "APPROVED", "authorCanPushToRepository": false,
							 "commit": null, "submittedAt": "2026-12-10T11:00:00Z"}
						],
						"pageInfo": {"endCursor": "c1", "hasNextPage": false}
					}}}
				}`))
			},
			expect: Reviews{
				{UserLogin: "stranger", State: "APPROVED", CanPush: false, CommitSHA: "head", SubmittedAt: at(10)},
				{UserLogin: "", State: "APPROVED", CanPush: false, CommitSHA: "", SubmittedAt: at(11)},
				{UserLogin: "bob", State: "APPROVED", CanPush: true, CommitSHA: "head", SubmittedAt: at(12)},
			},
		},
		{
			name: "success: next page",
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				gomock.InOrder(
					m.graphQL.EXPECT().Query(ctx, gomock.Any(), gomock.Any()).DoAndReturn(respond(t, nil, `{
						"repository": {"pullRequest": {"reviews": {
							"nodes": [{"author": {"login": "alice"}, "state": "APPROVED", "authorCanPushToRepository": true,
								"commit": {"oid": "old"}, "submittedAt": "2026-12-10T10:00:00Z"}],
							"pageInfo": {"endCursor": "c1", "hasNextPage": true}
						}}}
					}`)),
					m.graphQL.EXPECT().Query(ctx, gomock.Any(), gomock.Any()).DoAndReturn(respond(t, githubv4.NewString("c1"), `{
						"repository": {"pullRequest": {"reviews": {
							"nodes": [{"author": {"login": "alice"}, "state": "CHANGES_REQUESTED", "authorCanPushToRepository": true,
								"commit": {"oid": "head"}, "submittedAt": "2026-12-10T11:00:00Z"}],
							"pageInfo": {"endCursor": "c2", "hasNextPage": false}
						}}}
					}`)),
				)
			},
			expect: Reviews{
				{UserLogin: "alice", State: "APPROVED", CanPush: true, CommitSHA: "old", SubmittedAt: at(10)},
				{UserLogin: "alice", State: "CHANGES_REQUESTED", CanPush: true, CommitSHA: "head", SubmittedAt: at(11)},
			},
		},
		{
			name: "failure",
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.graphQL.EXPECT().Query(ctx, gomock.Any(), gomock.Any()).Return(assert.AnError)
			},
			expect:    nil,
			expectErr: assert.AnError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			m := newMock(ctrl)
			ctx := context.Background()
			tt.prepare(ctx, m, t)
			gh := newTestGithub(m)
			reviews, err := gh.ListReviews(ctx, 1)
			require.ErrorIs(t, err, tt.expectErr)
			require.Equal(t, tt.expect, reviews)
		})
	}
}

func TestReviews_Approves(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		reviews Reviews
		expect  int
	}{
		{
			name:    "no reviews",
			reviews: Reviews{},
			expect:  0,
		},
		{
			name: "one approval",
			reviews: Reviews{
				{UserLogin: "alice", State: "APPROVED", CanPush: true, CommitSHA: "head"},
			},
			expect: 1,
		},
		{
			name: "state is compared case-insensitively",
			reviews: Reviews{
				{UserLogin: "alice", State: "approved", CanPush: true, CommitSHA: "head"},
			},
			expect: 1,
		},
		{
			name: "approvals from different reviewers",
			reviews: Reviews{
				{UserLogin: "alice", State: "APPROVED", CanPush: true, CommitSHA: "head"},
				{UserLogin: "bob", State: "APPROVED", CanPush: true, CommitSHA: "head"},
			},
			expect: 2,
		},
		{
			name: "the same reviewer approving twice counts once",
			reviews: Reviews{
				{UserLogin: "alice", State: "APPROVED", CanPush: true, CommitSHA: "head"},
				{UserLogin: "alice", State: "APPROVED", CanPush: true, CommitSHA: "head"},
			},
			expect: 1,
		},
		{
			name: "a later change request withdraws the approval",
			reviews: Reviews{
				{UserLogin: "alice", State: "APPROVED", CanPush: true, CommitSHA: "head"},
				{UserLogin: "alice", State: "CHANGES_REQUESTED", CanPush: true, CommitSHA: "head"},
			},
			expect: 0,
		},
		{
			name: "an approval after a change request counts",
			reviews: Reviews{
				{UserLogin: "alice", State: "CHANGES_REQUESTED", CanPush: true, CommitSHA: "head"},
				{UserLogin: "alice", State: "APPROVED", CanPush: true, CommitSHA: "head"},
			},
			expect: 1,
		},
		{
			name: "a later comment keeps the approval",
			reviews: Reviews{
				{UserLogin: "alice", State: "APPROVED", CanPush: true, CommitSHA: "head"},
				{UserLogin: "alice", State: "COMMENTED", CanPush: true, CommitSHA: "head"},
			},
			expect: 1,
		},
		{
			name: "a dismissed approval does not count",
			reviews: Reviews{
				{UserLogin: "alice", State: "DISMISSED", CanPush: true, CommitSHA: "head"},
			},
			expect: 0,
		},
		{
			name: "comments and pending reviews are not approvals",
			reviews: Reviews{
				{UserLogin: "alice", State: "COMMENTED", CanPush: true, CommitSHA: "head"},
				{UserLogin: "bob", State: "PENDING", CanPush: true, CommitSHA: "head"},
			},
			expect: 0,
		},
		{
			// Anyone can approve a pull request in a public repository.
			name: "an approval by a reviewer without write access does not count",
			reviews: Reviews{
				{UserLogin: "stranger", State: "APPROVED", CanPush: false, CommitSHA: "head"},
			},
			expect: 0,
		},
		{
			name: "an approval of an earlier commit does not count",
			reviews: Reviews{
				{UserLogin: "alice", State: "APPROVED", CanPush: true, CommitSHA: "old"},
			},
			expect: 0,
		},
		{
			name: "a comment on the latest commit does not renew an approval of an earlier commit",
			reviews: Reviews{
				{UserLogin: "alice", State: "APPROVED", CanPush: true, CommitSHA: "old"},
				{UserLogin: "alice", State: "COMMENTED", CanPush: true, CommitSHA: "head"},
			},
			expect: 0,
		},
		{
			name: "approving the latest commit again counts",
			reviews: Reviews{
				{UserLogin: "alice", State: "APPROVED", CanPush: true, CommitSHA: "old"},
				{UserLogin: "alice", State: "APPROVED", CanPush: true, CommitSHA: "head"},
			},
			expect: 1,
		},
		{
			// GitHub shows reviews of deleted accounts without an author.
			name: "an approval without a reviewer does not count",
			reviews: Reviews{
				{UserLogin: "", State: "APPROVED", CanPush: true, CommitSHA: "head"},
			},
			expect: 0,
		},
		{
			name: "mixed reviewers",
			reviews: Reviews{
				{UserLogin: "alice", State: "APPROVED", CanPush: true, CommitSHA: "head"},
				{UserLogin: "bob", State: "APPROVED", CanPush: true, CommitSHA: "head"},
				{UserLogin: "carol", State: "COMMENTED", CanPush: true, CommitSHA: "head"},
				{UserLogin: "bob", State: "CHANGES_REQUESTED", CanPush: true, CommitSHA: "head"},
				{UserLogin: "carol", State: "APPROVED", CanPush: true, CommitSHA: "head"},
			},
			expect: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.expect, tt.reviews.Approves("head"))
		})
	}
}

func TestGithub_ListPullRequestComments(t *testing.T) {
	t.Parallel()
	type args struct {
		number int
	}
	tests := []struct {
		name      string
		args      args
		prepare   prepare
		expect    []*Comment
		expectErr error
	}{
		{
			name: "success",
			args: args{
				number: 1,
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				var query struct {
					Repository struct {
						PullRequest struct {
							Comments struct {
								Nodes    []*Comment
								PageInfo struct {
									EndCursor   githubv4.String
									HasNextPage bool
								}
							} `graphql:"comments(first: 100, after: $commentsCursor)"` // 100 per page.
						} `graphql:"pullRequest(number: $issueNumber)"`
					} `graphql:"repository(owner: $repositoryOwner, name: $repositoryName)"`
				}
				variables := map[string]any{
					"repositoryOwner": githubv4.String("test-owner"),
					"repositoryName":  githubv4.String("test-repo"),
					"issueNumber":     githubv4.Int(1),
					"commentsCursor":  (*githubv4.String)(nil), // Null after argument to get first page.
				}
				m.graphQL.EXPECT().Query(ctx, &query, variables).Return(nil)
			},
			expect:    nil,
			expectErr: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			m := newMock(ctrl)
			ctx := context.Background()
			tt.prepare(ctx, m, t)
			gh := newTestGithub(m)
			reviews, err := gh.ListPullRequestComments(ctx, tt.args.number)
			require.ErrorIs(t, err, tt.expectErr)
			require.Equal(t, tt.expect, reviews)
		})
	}
}

func TestGithub_ListPullRequestsByLabel(t *testing.T) {
	t.Parallel()
	type args struct {
		label string
		limit int
	}
	tests := []struct {
		name      string
		args      args
		prepare   prepare
		expect    []*PullRequest
		expectErr error
	}{
		{
			name: "success: mismatch label",
			args: args{
				label: "test-label",
				limit: 100,
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.pullRequest.EXPECT().List(ctx, "test-owner", "test-repo", &githubv3.PullRequestListOptions{
					State:     "open",
					Sort:      "created",
					Direction: "asc",
					ListOptions: githubv3.ListOptions{
						Page:    0,
						PerPage: 100,
					},
				}).Return([]*githubv3.PullRequest{
					{
						Labels: []*githubv3.Label{
							{
								Name:        "test-label-A",
								Description: new("test-description"),
							},
						},
						ID:     new(int64(100)),
						Number: new(100),
						Title:  new("test-title"),
						CreatedAt: &githubv3.Timestamp{
							Time: time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC),
						},
						Head: &githubv3.PullRequestBranch{
							SHA: new("test-head-sha"),
						},
						MergeableState: new("clean"),
					},
				}, &githubv3.Response{
					NextPage: 0,
				}, nil)
			},
			expect:    nil,
			expectErr: nil,
		},
		{
			name: "success: next page",
			args: args{
				label: "test-label",
				limit: 2,
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.pullRequest.EXPECT().List(ctx, "test-owner", "test-repo", &githubv3.PullRequestListOptions{
					State:     "open",
					Sort:      "created",
					Direction: "asc",
					ListOptions: githubv3.ListOptions{
						Page:    0,
						PerPage: 100,
					},
				}).Return([]*githubv3.PullRequest{
					{
						Labels: []*githubv3.Label{
							{
								Name:        "test-label",
								Description: new("test-description"),
							},
						},
						ID:     new(int64(100)),
						Number: new(100),
						Title:  new("test-title-A"),
						CreatedAt: &githubv3.Timestamp{
							Time: time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC),
						},
						Head: &githubv3.PullRequestBranch{
							SHA: new("test-head-sha"),
						},
						MergeableState: new("clean"),
					},
				}, &githubv3.Response{
					NextPage: 100,
				}, nil)
				m.pullRequest.EXPECT().List(ctx, "test-owner", "test-repo", &githubv3.PullRequestListOptions{
					State:     "open",
					Sort:      "created",
					Direction: "asc",
					ListOptions: githubv3.ListOptions{
						Page:    100,
						PerPage: 100,
					},
				}).Return([]*githubv3.PullRequest{
					{
						Labels: []*githubv3.Label{
							{
								Name:        "test-label",
								Description: new("test-description"),
							},
						},
						ID:     new(int64(101)),
						Number: new(101),
						Title:  new("test-title-B"),
						CreatedAt: &githubv3.Timestamp{
							Time: time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC),
						},
						Head: &githubv3.PullRequestBranch{
							SHA: new("test-head-sha"),
						},
						MergeableState: new("clean"),
					},
				}, &githubv3.Response{
					NextPage: 0,
				}, nil)
			},
			expect: []*PullRequest{
				{
					ID:             100,
					Number:         100,
					Title:          "test-title-A",
					CreatedAt:      time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC),
					HeadSHA:        "test-head-sha",
					MergeableState: "clean",
					Labels: []*Label{
						{
							Name:        "test-label",
							Description: "test-description",
						},
					},
				},
				{
					ID:             101,
					Number:         101,
					Title:          "test-title-B",
					CreatedAt:      time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC),
					HeadSHA:        "test-head-sha",
					MergeableState: "clean",
					Labels: []*Label{
						{
							Name:        "test-label",
							Description: "test-description",
						},
					},
				},
			},
		},
		{
			name: "failure",
			args: args{
				label: "test-label",
				limit: 100,
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.pullRequest.EXPECT().List(ctx, "test-owner", "test-repo", &githubv3.PullRequestListOptions{
					State:     "open",
					Sort:      "created",
					Direction: "asc",
					ListOptions: githubv3.ListOptions{
						Page:    0,
						PerPage: 100,
					},
				}).Return(nil, nil, assert.AnError)
			},
			expect:    nil,
			expectErr: assert.AnError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			m := newMock(ctrl)
			ctx := context.Background()
			tt.prepare(ctx, m, t)
			gh := newTestGithub(m)
			pullRequests, err := gh.ListPullRequestsByLabel(ctx, tt.args.label, tt.args.limit)
			require.ErrorIs(t, err, tt.expectErr)
			require.Equal(t, tt.expect, pullRequests)
		})
	}
}

func TestGithub_FindPullRequestByLabel(t *testing.T) {
	t.Parallel()
	type args struct {
		label string
	}
	tests := []struct {
		name      string
		args      args
		prepare   prepare
		expect    *PullRequest
		expectErr error
	}{
		{
			name: "success",
			args: args{
				label: "test-label",
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.pullRequest.EXPECT().List(ctx, "test-owner", "test-repo", &githubv3.PullRequestListOptions{
					State:     "open",
					Sort:      "created",
					Direction: "asc",
					ListOptions: githubv3.ListOptions{
						Page:    0,
						PerPage: 100,
					},
				}).Return([]*githubv3.PullRequest{
					{
						Labels: []*githubv3.Label{
							{
								Name:        "label",
								Description: new("description"),
							},
						},
						ID:     new(int64(10)),
						Number: new(10),
						Title:  new("test-title"),
						CreatedAt: &githubv3.Timestamp{
							Time: time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC),
						},
						Head: &githubv3.PullRequestBranch{
							SHA: new("test-head-sha"),
						},
						MergeableState: new("clean"),
					},
					{
						Labels: []*githubv3.Label{
							{
								Name:        "test-label",
								Description: new("test-description"),
							},
						},
						ID:     new(int64(100)),
						Number: new(100),
						Title:  new("test-title"),
						CreatedAt: &githubv3.Timestamp{
							Time: time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC),
						},
						Head: &githubv3.PullRequestBranch{
							SHA: new("test-head-sha"),
						},
						MergeableState: new("clean"),
					},
				}, &githubv3.Response{
					NextPage: 0,
				}, nil)
			},
			expect: &PullRequest{
				ID:             100,
				Number:         100,
				Title:          "test-title",
				CreatedAt:      time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC),
				HeadSHA:        "test-head-sha",
				MergeableState: "clean",
				Labels: []*Label{
					{
						Name:        "test-label",
						Description: "test-description",
					},
				},
			},
			expectErr: nil,
		},
		{
			name: "success: next page",
			args: args{
				label: "test-label",
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.pullRequest.EXPECT().List(ctx, "test-owner", "test-repo", &githubv3.PullRequestListOptions{
					State:     "open",
					Sort:      "created",
					Direction: "asc",
					ListOptions: githubv3.ListOptions{
						Page:    0,
						PerPage: 100,
					},
				}).Return([]*githubv3.PullRequest{
					{
						Labels: []*githubv3.Label{
							{
								Name:        "label",
								Description: new("description"),
							},
						},
						ID:     new(int64(10)),
						Number: new(10),
						Title:  new("test-title"),
						CreatedAt: &githubv3.Timestamp{
							Time: time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC),
						},
						Head: &githubv3.PullRequestBranch{
							SHA: new("test-head-sha"),
						},
						MergeableState: new("clean"),
					},
				}, &githubv3.Response{
					NextPage: 100,
				}, nil)
				m.pullRequest.EXPECT().List(ctx, "test-owner", "test-repo", &githubv3.PullRequestListOptions{
					State:     "open",
					Sort:      "created",
					Direction: "asc",
					ListOptions: githubv3.ListOptions{
						Page:    100,
						PerPage: 100,
					},
				}).Return([]*githubv3.PullRequest{
					{
						Labels: []*githubv3.Label{
							{
								Name:        "test-label",
								Description: new("test-description"),
							},
						},
						ID:     new(int64(100)),
						Number: new(100),
						Title:  new("test-title"),
						CreatedAt: &githubv3.Timestamp{
							Time: time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC),
						},
						Head: &githubv3.PullRequestBranch{
							SHA: new("test-head-sha"),
						},
						MergeableState: new("clean"),
					},
				}, &githubv3.Response{
					NextPage: 0,
				}, nil)
			},
			expect: &PullRequest{
				ID:             100,
				Number:         100,
				Title:          "test-title",
				CreatedAt:      time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC),
				HeadSHA:        "test-head-sha",
				MergeableState: "clean",
				Labels: []*Label{
					{
						Name:        "test-label",
						Description: "test-description",
					},
				},
			},
			expectErr: nil,
		},
		{
			name: "not found",
			args: args{
				label: "test-label",
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.pullRequest.EXPECT().List(ctx, "test-owner", "test-repo", &githubv3.PullRequestListOptions{
					State:     "open",
					Sort:      "created",
					Direction: "asc",
					ListOptions: githubv3.ListOptions{
						Page:    0,
						PerPage: 100,
					},
				}).Return([]*githubv3.PullRequest{
					{
						Labels: []*githubv3.Label{
							{
								Name:        "label",
								Description: new("description"),
							},
						},
						ID:     new(int64(10)),
						Number: new(10),
						Title:  new("test-title"),
						CreatedAt: &githubv3.Timestamp{
							Time: time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC),
						},
						Head: &githubv3.PullRequestBranch{
							SHA: new("test-head-sha"),
						},
						MergeableState: new("clean"),
					},
				}, &githubv3.Response{
					NextPage: 0,
				}, nil)
			},
			expect:    nil,
			expectErr: ErrNotFound,
		},
		{
			name: "failure",
			args: args{
				label: "test-label",
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.pullRequest.EXPECT().List(ctx, "test-owner", "test-repo", &githubv3.PullRequestListOptions{
					State:     "open",
					Sort:      "created",
					Direction: "asc",
					ListOptions: githubv3.ListOptions{
						Page:    0,
						PerPage: 100,
					},
				}).Return(nil, nil, assert.AnError)
			},
			expect:    nil,
			expectErr: assert.AnError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			m := newMock(ctrl)
			ctx := context.Background()
			tt.prepare(ctx, m, t)
			gh := newTestGithub(m)
			pullRequest, err := gh.FindPullRequestByLabel(ctx, tt.args.label)
			require.ErrorIs(t, err, tt.expectErr)
			require.Equal(t, tt.expect, pullRequest)
		})
	}
}

func TestGithub_AddPullRequestLabels(t *testing.T) {
	t.Parallel()
	type args struct {
		number int
		labels []string
	}
	tests := []struct {
		name    string
		args    args
		prepare prepare
		expect  error
	}{
		{
			name: "success",
			args: args{
				number: 1,
				labels: []string{
					"test-label",
				},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.issues.EXPECT().AddLabelsToIssue(ctx, "test-owner", "test-repo", 1, []string{"test-label"}).Return([]*githubv3.Label{}, &githubv3.Response{}, nil)
			},
			expect: nil,
		},
		{
			name: "failure",
			args: args{
				number: 1,
				labels: []string{
					"test-label",
				},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.issues.EXPECT().AddLabelsToIssue(ctx, "test-owner", "test-repo", 1, []string{"test-label"}).Return(nil, nil, assert.AnError)
			},
			expect: assert.AnError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			m := newMock(ctrl)
			ctx := context.Background()
			tt.prepare(ctx, m, t)
			gh := newTestGithub(m)
			err := gh.AddPullRequestLabels(ctx, tt.args.number, tt.args.labels)
			require.ErrorIs(t, err, tt.expect)
		})
	}
}

func TestGithub_ListFiles(t *testing.T) {
	t.Parallel()
	type args struct {
		number int
	}
	tests := []struct {
		name      string
		args      args
		prepare   prepare
		expect    []string
		expectErr error
	}{
		{
			name: "success",
			args: args{
				number: 1,
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.pullRequest.EXPECT().ListFiles(ctx, "test-owner", "test-repo", 1, &githubv3.ListOptions{
					Page:    0,
					PerPage: 100,
				}).Return([]*githubv3.CommitFile{
					{
						Status:           new("created"),
						Filename:         new("test1.tf"),
						PreviousFilename: nil,
					},
				}, &githubv3.Response{
					NextPage: 100,
				}, nil)
				m.pullRequest.EXPECT().ListFiles(ctx, "test-owner", "test-repo", 1, &githubv3.ListOptions{
					Page:    100,
					PerPage: 100,
				}).Return([]*githubv3.CommitFile{
					{
						Status:           new("renamed"),
						Filename:         new("test2.tf"),
						PreviousFilename: new("test.tf"),
					},
				}, &githubv3.Response{}, nil)
			},
			expect:    []string{"test1.tf", "test2.tf", "test.tf"},
			expectErr: nil,
		},
		{
			name: "failure: 404",
			args: args{
				number: 1,
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.pullRequest.EXPECT().ListFiles(ctx, "test-owner", "test-repo", 1, &githubv3.ListOptions{
					Page:    0,
					PerPage: 100,
				}).Return(nil, nil, &githubv3.ErrorResponse{
					Response: &http.Response{
						StatusCode: http.StatusNotFound,
					},
				}).Times(5)
			},
			expectErr: &githubv3.ErrorResponse{
				Response: &http.Response{
					StatusCode: http.StatusNotFound,
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			m := newMock(ctrl)
			ctx := context.Background()
			tt.prepare(ctx, m, t)
			gh := newTestGithub(m)
			files, err := gh.ListFiles(ctx, tt.args.number)
			require.Equal(t, tt.expect, files)
			require.ErrorIs(t, err, tt.expectErr)
		})
	}
}

func TestGithub_CreateCommitStatus(t *testing.T) {
	t.Parallel()
	type args struct {
		commitStatus *CommitStatus
	}
	tests := []struct {
		name      string
		args      args
		prepare   prepare
		expectErr error
	}{
		{
			name: "success",
			args: args{
				commitStatus: &CommitStatus{
					Sha:       "test-sha",
					Status:    PendingStatus,
					TargetURL: "test-target-url",
					Desc:      "test-description",
					Context:   "test-context",
				},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.repositories.EXPECT().CreateStatus(ctx, "test-owner", "test-repo", "test-sha", githubv3.RepoStatus{
					State:       new("pending"),
					TargetURL:   new("test-target-url"),
					Description: new("test-description"),
					Context:     new("test-context"),
				}).Return(&githubv3.RepoStatus{}, &githubv3.Response{}, nil)
			},
			expectErr: nil,
		},
		{
			name: "failure",
			args: args{
				commitStatus: &CommitStatus{
					Sha:       "test-sha",
					Status:    PendingStatus,
					TargetURL: "test-target-url",
					Desc:      "test-description",
					Context:   "test-context",
				},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.repositories.EXPECT().CreateStatus(ctx, "test-owner", "test-repo", "test-sha", githubv3.RepoStatus{
					State:       new("pending"),
					TargetURL:   new("test-target-url"),
					Description: new("test-description"),
					Context:     new("test-context"),
				}).Return(nil, nil, assert.AnError)
			},
			expectErr: assert.AnError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			m := newMock(ctrl)
			ctx := context.Background()
			tt.prepare(ctx, m, t)
			gh := newTestGithub(m)
			err := gh.CreateCommitStatus(ctx, tt.args.commitStatus)
			require.ErrorIs(t, err, tt.expectErr)
		})
	}
}

func TestGithub_GetPullRequest(t *testing.T) {
	t.Parallel()
	type args struct {
		number int
	}
	tests := []struct {
		name      string
		args      args
		prepare   prepare
		expect    *PullRequest
		expectErr error
	}{
		{
			name: "success",
			args: args{
				number: 1,
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.pullRequest.EXPECT().Get(ctx, "test-owner", "test-repo", 1).Return(&githubv3.PullRequest{
					ID:        new(int64(1)),
					Number:    new(1),
					Title:     new("title"),
					CreatedAt: &githubv3.Timestamp{Time: time.Date(2025, 2, 15, 12, 0, 0, 0, time.UTC)},
					Head: &githubv3.PullRequestBranch{
						SHA: new("sha"),
					},
					Base: &githubv3.PullRequestBranch{
						Ref:  new("release/1.0"),
						Repo: &githubv3.Repository{DefaultBranch: new("main")},
					},
					MergeableState: new("unstable"),
					Labels: []*githubv3.Label{
						{
							Name:        "label",
							Description: new("description"),
						},
					},
				}, &githubv3.Response{
					NextPage: 0,
				}, nil)
			},
			expect: &PullRequest{
				ID:             1,
				Number:         1,
				Title:          "title",
				CreatedAt:      time.Date(2025, 2, 15, 12, 0, 0, 0, time.UTC),
				HeadSHA:        "sha",
				BaseBranch:     "release/1.0",
				DefaultBranch:  "main",
				MergeableState: "unstable",
				Labels: []*Label{
					{
						Name:        "label",
						Description: "description",
					},
				},
			},
			expectErr: nil,
		},
		{
			name: "not found",
			args: args{
				number: 1,
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.pullRequest.EXPECT().Get(ctx, "test-owner", "test-repo", 1).Return(nil, nil, &githubv3.ErrorResponse{
					Response: &http.Response{
						StatusCode: http.StatusNotFound,
					},
				}).Times(5)
			},
			expect: nil,
			expectErr: &githubv3.ErrorResponse{
				Response: &http.Response{
					StatusCode: http.StatusNotFound,
				},
			},
		},
		{
			name: "failure",
			args: args{
				number: 1,
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.pullRequest.EXPECT().Get(ctx, "test-owner", "test-repo", 1).Return(nil, nil, assert.AnError)
			},
			expectErr: assert.AnError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			m := newMock(ctrl)
			ctx := context.Background()
			tt.prepare(ctx, m, t)
			gh := newTestGithub(m)
			pr, err := gh.GetPullRequest(ctx, tt.args.number)
			require.ErrorIs(t, err, tt.expectErr)
			require.Equal(t, tt.expect, pr)
		})
	}
}

func TestGithub_ListBranchChanges(t *testing.T) {
	t.Parallel()
	files := func(n int) []*githubv3.CommitFile {
		files := make([]*githubv3.CommitFile, n)
		for i := range files {
			files[i] = &githubv3.CommitFile{Filename: new("main.tf"), Status: new("modified")}
		}
		return files
	}
	tests := []struct {
		name       string
		comparison *githubv3.CommitsComparison
		err        error
		expect     *BranchChanges
		expectErr  error
	}{
		{
			name: "the branch has new commits",
			comparison: &githubv3.CommitsComparison{Status: new("ahead"), Files: []*githubv3.CommitFile{
				{Filename: new("a.tf"), Status: new("modified")},
				{Filename: new("new.tf"), PreviousFilename: new("old.tf"), Status: new("renamed")},
			}},
			expect: &BranchChanges{HasCommit: true, Files: []string{"a.tf", "new.tf", "old.tf"}, IsComplete: true},
		},
		{
			name:       "the commit is the latest one",
			comparison: &githubv3.CommitsComparison{Status: new("identical")},
			expect:     &BranchChanges{HasCommit: true, Files: []string{}, IsComplete: true},
		},
		{
			name:       "the branch was reset to an earlier commit",
			comparison: &githubv3.CommitsComparison{Status: new("behind")},
			expect:     &BranchChanges{Files: []string{}, IsComplete: true},
		},
		{
			name:       "the head of a pull request",
			comparison: &githubv3.CommitsComparison{Status: new("diverged"), Files: files(1)},
			expect:     &BranchChanges{Files: []string{"main.tf"}, IsComplete: true},
		},
		{
			name:      "the commit does not exist",
			err:       &githubv3.ErrorResponse{Response: &http.Response{StatusCode: http.StatusNotFound}},
			expectErr: ErrNotFound,
		},
		{name: "failure", err: assert.AnError, expectErr: assert.AnError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := newMock(gomock.NewController(t))
			ctx := context.Background()
			m.repositories.EXPECT().CompareCommits(ctx, "test-owner", "test-repo", "test-sha", "refs/heads/release/1.0", gomock.Any()).
				Return(tt.comparison, nil, tt.err)

			changes, err := newTestGithub(m).ListBranchChanges(ctx, "test-sha", "release/1.0")
			require.ErrorIs(t, err, tt.expectErr)
			assert.Equal(t, tt.expect, changes)
		})
	}

	// GitHub lists 300 files at most, without telling that there are more.
	for n, expect := range map[int]bool{299: true, 300: false} {
		t.Run(fmt.Sprintf("%d files", n), func(t *testing.T) {
			t.Parallel()
			m := newMock(gomock.NewController(t))
			m.repositories.EXPECT().CompareCommits(gomock.Any(), "test-owner", "test-repo", "test-sha", "refs/heads/main", gomock.Any()).
				Return(&githubv3.CommitsComparison{Status: new("ahead"), Files: files(n)}, nil, nil)

			changes, err := newTestGithub(m).ListBranchChanges(context.Background(), "test-sha", "main")
			require.NoError(t, err)
			assert.Len(t, changes.Files, n)
			assert.Equal(t, expect, changes.IsComplete)
		})
	}
}

func TestGithub_GetFile(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		file *githubv3.RepositoryContent
		// dir is what GitHub returns instead of file for a directory.
		dir       []*githubv3.RepositoryContent
		err       error
		expect    string
		expectErr error
	}{
		{
			name:   "success",
			file:   &githubv3.RepositoryContent{Encoding: new("base64"), Content: new("dmVyc2lvbjogMQo=\n")},
			expect: "version: 1\n",
		},
		{
			name:      "not found",
			err:       &githubv3.ErrorResponse{Response: &http.Response{StatusCode: http.StatusNotFound}},
			expectErr: ErrNotFound,
		},
		{
			name:      "a directory",
			dir:       []*githubv3.RepositoryContent{{Name: new("mu.yaml")}},
			expectErr: errNotFile,
		},
		{
			name:      "failure",
			err:       assert.AnError,
			expectErr: assert.AnError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := newMock(gomock.NewController(t))
			ctx := context.Background()
			m.repositories.EXPECT().GetContents(ctx, "test-owner", "test-repo", ".github/mu.yaml",
				&githubv3.RepositoryContentGetOptions{Ref: "refs/heads/release/1.0"}).Return(tt.file, tt.dir, nil, tt.err)

			content, err := newTestGithub(m).GetFile(ctx, ".github/mu.yaml", "release/1.0")
			require.ErrorIs(t, err, tt.expectErr)
			assert.Equal(t, tt.expect, string(content))
		})
	}
}

func TestGithub_CanPush(t *testing.T) {
	t.Parallel()
	level := func(permission string) *githubv3.RepositoryPermissionLevel {
		return &githubv3.RepositoryPermissionLevel{Permission: new(permission)}
	}
	tests := []struct {
		name      string
		level     *githubv3.RepositoryPermissionLevel
		err       error
		expect    bool
		expectErr error
	}{
		{name: "admin", level: level("admin"), expect: true},
		{name: "write", level: level("write"), expect: true},
		{name: "read, as everyone in a public repository", level: level("read")},
		{name: "none, as the bot of a GitHub App", level: level("none")},
		{name: "no permission in the response", level: &githubv3.RepositoryPermissionLevel{}},
		{name: "not a user", err: &githubv3.ErrorResponse{Response: &http.Response{StatusCode: http.StatusNotFound}}},
		{name: "failure", err: assert.AnError, expectErr: assert.AnError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := newMock(gomock.NewController(t))
			ctx := context.Background()
			m.repositories.EXPECT().GetPermissionLevel(ctx, "test-owner", "test-repo", "alice").Return(tt.level, nil, tt.err)

			canPush, err := newTestGithub(m).CanPush(ctx, "alice")
			require.ErrorIs(t, err, tt.expectErr)
			assert.Equal(t, tt.expect, canPush)
		})
	}

	t.Run("a comment without an author", func(t *testing.T) {
		t.Parallel()
		canPush, err := newTestGithub(newMock(gomock.NewController(t))).CanPush(context.Background(), "")
		require.NoError(t, err)
		assert.False(t, canPush)
	})
}

// thisRepositoryRun is the workflow run of an artifact that this repository's own code uploaded.
var thisRepositoryRun = &githubv3.ArtifactWorkflowRun{
	ID:               new(int64(1)),
	RepositoryID:     new(int64(100)),
	HeadRepositoryID: new(int64(100)),
}

// forkRun is the workflow run of an artifact that a pull request from a fork uploaded.
var forkRun = &githubv3.ArtifactWorkflowRun{
	ID:               new(int64(2)),
	RepositoryID:     new(int64(100)),
	HeadRepositoryID: new(int64(200)),
}

func TestGithub_MultiGetArtifactsByNames(t *testing.T) {
	t.Parallel()
	type args struct {
		names []string
	}
	tests := []struct {
		name      string
		args      args
		prepare   prepare
		expect    Artifacts
		expectErr error
	}{
		{
			name: "success",
			args: args{
				names: []string{"test.tfplan"},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.actions.EXPECT().ListArtifacts(ctx, "test-owner", "test-repo", &githubv3.ListArtifactsOptions{
					ListOptions: githubv3.ListOptions{
						Page:    0,
						PerPage: 100,
					},
				}).Return(&githubv3.ArtifactList{
					Artifacts: []*githubv3.Artifact{
						{
							ID:          new(int64(1)),
							Name:        new("hoge.tfplan"),
							CreatedAt:   &githubv3.Timestamp{Time: time.Date(2025, 2, 15, 12, 0, 0, 0, time.UTC)},
							WorkflowRun: thisRepositoryRun,
						},
						{
							ID:          new(int64(10)),
							Name:        new("test.tfplan"),
							CreatedAt:   &githubv3.Timestamp{Time: time.Date(2025, 2, 12, 10, 0, 0, 0, time.UTC)},
							WorkflowRun: thisRepositoryRun,
						},
						{
							ID:          new(int64(20)),
							Name:        new("test.tfplan"),
							CreatedAt:   &githubv3.Timestamp{Time: time.Date(2025, 2, 15, 12, 0, 0, 0, time.UTC)},
							WorkflowRun: thisRepositoryRun,
						},
					},
				}, &githubv3.Response{
					NextPage: 0,
				}, nil)
			},
			expect: Artifacts{
				"test.tfplan": &Artifact{
					ID:        20,
					Name:      "test.tfplan",
					CreatedAt: time.Date(2025, 2, 15, 12, 0, 0, 0, time.UTC),
				},
			},
			expectErr: nil,
		},
		{
			name: "success: next page",
			args: args{
				names: []string{"test.tfplan"},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.actions.EXPECT().ListArtifacts(ctx, "test-owner", "test-repo", &githubv3.ListArtifactsOptions{
					ListOptions: githubv3.ListOptions{
						Page:    0,
						PerPage: 100,
					},
				}).Return(&githubv3.ArtifactList{
					Artifacts: []*githubv3.Artifact{
						{
							ID:          new(int64(1)),
							Name:        new("hoge.tfplan"),
							CreatedAt:   &githubv3.Timestamp{Time: time.Date(2025, 2, 15, 12, 0, 0, 0, time.UTC)},
							WorkflowRun: thisRepositoryRun,
						},
						{
							ID:          new(int64(10)),
							Name:        new("test.tfplan"),
							CreatedAt:   &githubv3.Timestamp{Time: time.Date(2025, 2, 12, 10, 0, 0, 0, time.UTC)},
							WorkflowRun: thisRepositoryRun,
						},
					},
				}, &githubv3.Response{
					NextPage: 100,
				}, nil)
				m.actions.EXPECT().ListArtifacts(ctx, "test-owner", "test-repo", &githubv3.ListArtifactsOptions{
					ListOptions: githubv3.ListOptions{
						Page:    100,
						PerPage: 100,
					},
				}).Return(&githubv3.ArtifactList{
					Artifacts: []*githubv3.Artifact{
						{
							ID:          new(int64(20)),
							Name:        new("test.tfplan"),
							CreatedAt:   &githubv3.Timestamp{Time: time.Date(2025, 2, 15, 12, 0, 0, 0, time.UTC)},
							WorkflowRun: thisRepositoryRun,
						},
					},
				}, &githubv3.Response{
					NextPage: 0,
				}, nil)
			},
			expect: Artifacts{
				"test.tfplan": &Artifact{
					ID:        20,
					Name:      "test.tfplan",
					CreatedAt: time.Date(2025, 2, 15, 12, 0, 0, 0, time.UTC),
				},
			},
			expectErr: nil,
		},
		{
			// A pull request from a fork can upload an artifact under the name of a plan file.
			name: "artifacts uploaded by runs for forks are ignored",
			args: args{
				names: []string{"test.tfplan", "fork-only.tfplan"},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.actions.EXPECT().ListArtifacts(ctx, "test-owner", "test-repo", &githubv3.ListArtifactsOptions{
					ListOptions: githubv3.ListOptions{
						Page:    0,
						PerPage: 100,
					},
				}).Return(&githubv3.ArtifactList{
					Artifacts: []*githubv3.Artifact{
						{
							ID:          new(int64(10)),
							Name:        new("test.tfplan"),
							CreatedAt:   &githubv3.Timestamp{Time: time.Date(2025, 2, 12, 10, 0, 0, 0, time.UTC)},
							WorkflowRun: thisRepositoryRun,
						},
						{
							// Newer than the plan file of this repository.
							ID:          new(int64(30)),
							Name:        new("test.tfplan"),
							CreatedAt:   &githubv3.Timestamp{Time: time.Date(2025, 2, 16, 12, 0, 0, 0, time.UTC)},
							WorkflowRun: forkRun,
						},
						{
							ID:          new(int64(40)),
							Name:        new("fork-only.tfplan"),
							CreatedAt:   &githubv3.Timestamp{Time: time.Date(2025, 2, 16, 12, 0, 0, 0, time.UTC)},
							WorkflowRun: forkRun,
						},
						{
							// The run's repositories are unknown.
							ID:        new(int64(50)),
							Name:      new("test.tfplan"),
							CreatedAt: &githubv3.Timestamp{Time: time.Date(2025, 2, 17, 12, 0, 0, 0, time.UTC)},
						},
						{
							ID:          new(int64(60)),
							Name:        new("test.tfplan"),
							CreatedAt:   &githubv3.Timestamp{Time: time.Date(2025, 2, 17, 12, 0, 0, 0, time.UTC)},
							WorkflowRun: &githubv3.ArtifactWorkflowRun{ID: new(int64(3)), RepositoryID: new(int64(100))},
						},
					},
				}, &githubv3.Response{
					NextPage: 0,
				}, nil)
			},
			expect: Artifacts{
				"test.tfplan": &Artifact{
					ID:        10,
					Name:      "test.tfplan",
					CreatedAt: time.Date(2025, 2, 12, 10, 0, 0, 0, time.UTC),
				},
			},
			expectErr: nil,
		},
		{
			name: "failure",
			args: args{
				names: []string{"test.tfplan"},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.actions.EXPECT().ListArtifacts(ctx, "test-owner", "test-repo", &githubv3.ListArtifactsOptions{
					ListOptions: githubv3.ListOptions{
						Page:    0,
						PerPage: 100,
					},
				}).Return(nil, nil, assert.AnError)
			},
			expect:    nil,
			expectErr: assert.AnError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			m := newMock(ctrl)
			ctx := context.Background()
			tt.prepare(ctx, m, t)
			gh := newTestGithub(m)
			pr, err := gh.MultiGetArtifactsByNames(ctx, tt.args.names)
			require.ErrorIs(t, err, tt.expectErr)
			require.Equal(t, tt.expect, pr)
		})
	}
}

func TestGithub_DownloadArtifact(t *testing.T) {
	t.Parallel()
	type args struct {
		id      int64
		handler func(w http.ResponseWriter, r *http.Request)
	}
	tests := []struct {
		name      string
		args      args
		prepare   prepare
		expect    []byte
		expectErr error
	}{
		{
			name: "success",
			args: args{
				id: 1,
				handler: func(w http.ResponseWriter, r *http.Request) {
					w.Write([]byte("ok"))
				},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				u, err := url.Parse(m.artifactServerURL)
				require.NoError(t, err)
				m.actions.EXPECT().DownloadArtifact(ctx, "test-owner", "test-repo", int64(1), 3).Return(&url.URL{
					Scheme: u.Scheme,
					Host:   u.Host,
					Path:   "test",
				}, &githubv3.Response{}, nil)
			},
			expect:    []byte("ok"),
			expectErr: nil,
		},
		{
			name: "failed to actions.DownloadArtifact",
			args: args{
				id:      1,
				handler: func(w http.ResponseWriter, r *http.Request) {},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.actions.EXPECT().DownloadArtifact(ctx, "test-owner", "test-repo", int64(1), 3).Return(nil, nil, assert.AnError)
			},
			expect:    nil,
			expectErr: assert.AnError,
		},
		{
			name: "failed to internal server error",
			args: args{
				id: 1,
				handler: func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusInternalServerError)
					w.Write([]byte("error"))
				},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				u, err := url.Parse(m.artifactServerURL)
				require.NoError(t, err)
				m.actions.EXPECT().DownloadArtifact(ctx, "test-owner", "test-repo", int64(1), 3).Return(&url.URL{
					Scheme: u.Scheme,
					Host:   u.Host,
					Path:   "test",
				}, &githubv3.Response{}, nil)
			},
			expect:    nil,
			expectErr: errUnexpectedStatus,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			ts := httptest.NewServer(http.HandlerFunc(tt.args.handler))
			defer ts.Close()
			m := newMock(ctrl)
			m.client = ts.Client()
			m.artifactServerURL = ts.URL
			ctx := context.Background()
			tt.prepare(ctx, m, t)
			gh := newTestGithub(m)
			file := new(bytes.Buffer)
			err := gh.DownloadArtifact(ctx, tt.args.id, file)
			require.ErrorIs(t, err, tt.expectErr)
			require.Equal(t, tt.expect, file.Bytes())
		})
	}
}

func TestGithub_DeleteArtifactsByNames(t *testing.T) {
	t.Parallel()
	type args struct {
		names []string
	}
	tests := []struct {
		name      string
		args      args
		prepare   prepare
		expectErr error
	}{
		{
			name: "success",
			args: args{
				names: []string{"test.tfplan"},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.actions.EXPECT().ListArtifacts(ctx, "test-owner", "test-repo", &githubv3.ListArtifactsOptions{
					Name: new("test.tfplan"),
					ListOptions: githubv3.ListOptions{
						Page:    0,
						PerPage: 100,
					},
				}).Return(&githubv3.ArtifactList{
					Artifacts: []*githubv3.Artifact{
						{
							ID:        new(int64(1)),
							Name:      new("hoge.tfplan"),
							CreatedAt: &githubv3.Timestamp{Time: time.Date(2025, 2, 15, 12, 0, 0, 0, time.UTC)},
						},
						{
							ID:        new(int64(10)),
							Name:      new("test.tfplan"),
							CreatedAt: &githubv3.Timestamp{Time: time.Date(2025, 2, 12, 10, 0, 0, 0, time.UTC)},
						},
						{
							ID:        new(int64(20)),
							Name:      new("test.tfplan"),
							CreatedAt: &githubv3.Timestamp{Time: time.Date(2025, 2, 15, 12, 0, 0, 0, time.UTC)},
						},
					},
				}, &githubv3.Response{}, nil)
				m.actions.EXPECT().DeleteArtifact(ctx, "test-owner", "test-repo", int64(10)).Return(&githubv3.Response{}, nil)
				m.actions.EXPECT().DeleteArtifact(ctx, "test-owner", "test-repo", int64(20)).Return(&githubv3.Response{}, nil)
			},
			expectErr: nil,
		},
		{
			name: "success: next page",
			args: args{
				names: []string{"test.tfplan"},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.actions.EXPECT().ListArtifacts(ctx, "test-owner", "test-repo", &githubv3.ListArtifactsOptions{
					Name: new("test.tfplan"),
					ListOptions: githubv3.ListOptions{
						Page:    0,
						PerPage: 100,
					},
				}).Return(&githubv3.ArtifactList{
					Artifacts: []*githubv3.Artifact{
						{
							ID:        new(int64(1)),
							Name:      new("hoge.tfplan"),
							CreatedAt: &githubv3.Timestamp{Time: time.Date(2025, 2, 15, 12, 0, 0, 0, time.UTC)},
						},
						{
							ID:        new(int64(10)),
							Name:      new("test.tfplan"),
							CreatedAt: &githubv3.Timestamp{Time: time.Date(2025, 2, 12, 10, 0, 0, 0, time.UTC)},
						},
					},
				}, &githubv3.Response{
					NextPage: 100,
				}, nil)
				m.actions.EXPECT().DeleteArtifact(ctx, "test-owner", "test-repo", int64(10)).Return(&githubv3.Response{}, nil)
				m.actions.EXPECT().ListArtifacts(ctx, "test-owner", "test-repo", &githubv3.ListArtifactsOptions{
					Name: new("test.tfplan"),
					ListOptions: githubv3.ListOptions{
						Page:    100,
						PerPage: 100,
					},
				}).Return(&githubv3.ArtifactList{
					Artifacts: []*githubv3.Artifact{
						{
							ID:        new(int64(20)),
							Name:      new("test.tfplan"),
							CreatedAt: &githubv3.Timestamp{Time: time.Date(2025, 2, 15, 12, 0, 0, 0, time.UTC)},
						},
					},
				}, &githubv3.Response{
					NextPage: 0,
				}, nil)
				m.actions.EXPECT().DeleteArtifact(ctx, "test-owner", "test-repo", int64(20)).Return(&githubv3.Response{}, nil)
			},
			expectErr: nil,
		},
		{
			name: "failed to list artifacts",
			args: args{
				names: []string{
					"test.tfplan",
				},
			},
			prepare: func(ctx context.Context, m *mock, t *testing.T) {
				m.actions.EXPECT().ListArtifacts(ctx, "test-owner", "test-repo", &githubv3.ListArtifactsOptions{
					Name: new("test.tfplan"),
					ListOptions: githubv3.ListOptions{
						Page:    0,
						PerPage: 100,
					},
				}).Return(nil, nil, assert.AnError)
			},
			expectErr: assert.AnError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			m := newMock(ctrl)
			ctx := context.Background()
			tt.prepare(ctx, m, t)
			gh := newTestGithub(m)
			err := gh.DeleteArtifactsByNames(ctx, tt.args.names)
			require.ErrorIs(t, err, tt.expectErr)
		})
	}
}

// fakeArtifacts serves artifacts in pages of 100 like GitHub: a deletion moves the ones after it.
type fakeArtifacts struct {
	sdk.Actions
	artifacts []*githubv3.Artifact
	// gone are the IDs that are listed but no longer exist when they are deleted.
	gone []int64
}

func newFakeArtifacts(names ...string) *fakeArtifacts {
	f := &fakeArtifacts{}
	for i, name := range names {
		f.artifacts = append(f.artifacts, &githubv3.Artifact{ID: new(int64(i + 1)), Name: new(name)})
	}
	return f
}

func (f *fakeArtifacts) ListArtifacts(
	_ context.Context, _, _ string, opts *githubv3.ListArtifactsOptions,
) (*githubv3.ArtifactList, *githubv3.Response, error) {
	var found []*githubv3.Artifact
	for _, artifact := range f.artifacts {
		if opts.Name == nil || *opts.Name == artifact.GetName() {
			found = append(found, artifact)
		}
	}
	page := max(opts.Page, 1)
	start, end := min((page-1)*opts.PerPage, len(found)), min(page*opts.PerPage, len(found))
	resp := &githubv3.Response{}
	if end < len(found) {
		resp.NextPage = page + 1
	}
	return &githubv3.ArtifactList{Artifacts: found[start:end]}, resp, nil
}

func (f *fakeArtifacts) DeleteArtifact(_ context.Context, _, _ string, id int64) (*githubv3.Response, error) {
	if slices.Contains(f.gone, id) {
		return nil, &githubv3.ErrorResponse{Response: &http.Response{StatusCode: http.StatusNotFound}}
	}
	f.artifacts = slices.DeleteFunc(f.artifacts, func(a *githubv3.Artifact) bool { return a.GetID() == id })
	return &githubv3.Response{}, nil
}

func (f *fakeArtifacts) names() []string {
	names := make([]string, 0, len(f.artifacts))
	for _, artifact := range f.artifacts {
		names = append(names, artifact.GetName())
	}
	return names
}

func TestGithub_DeleteArtifacts(t *testing.T) {
	t.Parallel()
	isPlan := func(name string) bool { return strings.HasPrefix(name, "plan-") }

	t.Run("several pages", func(t *testing.T) {
		t.Parallel()
		// 250 artifacts, of which every other one is a plan.
		var names, expect []string
		for i := range 125 {
			other := fmt.Sprintf("other-%d", i)
			names = append(names, fmt.Sprintf("plan-%d", i), other)
			expect = append(expect, other)
		}
		actions := newFakeArtifacts(names...)
		gh := &github{actions: actions}
		require.NoError(t, gh.DeleteArtifacts(context.Background(), isPlan))
		require.Equal(t, expect, actions.names())
	})

	t.Run("one that is gone already", func(t *testing.T) {
		t.Parallel()
		actions := newFakeArtifacts("plan-1", "plan-2")
		actions.gone = []int64{1}
		gh := &github{actions: actions}
		require.NoError(t, gh.DeleteArtifacts(context.Background(), isPlan))
		require.Equal(t, []string{"plan-1"}, actions.names())
	})

	t.Run("failed to delete", func(t *testing.T) {
		t.Parallel()
		m := newMock(gomock.NewController(t))
		ctx := context.Background()
		m.actions.EXPECT().ListArtifacts(ctx, "test-owner", "test-repo", gomock.Any()).
			Return(&githubv3.ArtifactList{Artifacts: newFakeArtifacts("plan-1").artifacts}, &githubv3.Response{}, nil)
		m.actions.EXPECT().DeleteArtifact(ctx, "test-owner", "test-repo", int64(1)).Return(nil, assert.AnError)
		require.ErrorIs(t, newTestGithub(m).DeleteArtifacts(ctx, isPlan), assert.AnError)
	})
}
