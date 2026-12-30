package github

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/cenkalti/backoff/v5"
	githubRatelimit "github.com/gofri/go-github-ratelimit/v2/github_ratelimit"
	githubv3 "github.com/google/go-github/v93/github"
	"github.com/shurcooL/githubv4"
	"golang.org/x/oauth2"

	"github.com/yu-icchi/mu/pkg/github/sdk"
)

const (
	MaxCommentLen = 65536
	ActionBotName = "github-actions"
)

//go:generate mkdir -p mock
//go:generate go tool mockgen -source=github.go -package=mock -destination=mock/mock.go Github

type Github interface {
	CreateIssueComment(ctx context.Context, number int, body string) error
	HideIssueComment(ctx context.Context, nodeID string) error
	CreateIssueCommentReaction(ctx context.Context, commentID int64, content string) error
	CreateLabel(ctx context.Context, name, description, color string) error
	DeleteLabel(ctx context.Context, label string) error
	GetLabel(ctx context.Context, label string) (*Label, error)
	ListReviews(ctx context.Context, number int) (Reviews, error)
	ListPullRequestComments(ctx context.Context, number int) ([]*Comment, error)
	ListPullRequestsByLabel(ctx context.Context, label string, limit int) ([]*PullRequest, error)
	FindPullRequestByLabel(ctx context.Context, label string) (*PullRequest, error)
	AddPullRequestLabels(ctx context.Context, number int, labels []string) error
	ListFiles(ctx context.Context, number int) ([]string, error)
	CreateCommitStatus(ctx context.Context, commitStatus *CommitStatus) error
	SucceededStatuses(ctx context.Context, sha string) (map[string]bool, error)
	GetPullRequest(ctx context.Context, number int) (*PullRequest, error)
	MergeBlockers(ctx context.Context, number int, sha string, isOwn func(name string) bool) ([]string, error)
	ListBranchChanges(ctx context.Context, commit, branch string) (*BranchChanges, error)
	GetFile(ctx context.Context, path, branch string) ([]byte, error)
	CanPush(ctx context.Context, login string) (bool, error)
	MultiGetArtifactsByNames(ctx context.Context, names []string) (Artifacts, error)
	DownloadArtifact(ctx context.Context, id int64, file io.Writer) error
	DeleteArtifactsByNames(ctx context.Context, names []string) error
	DeleteArtifacts(ctx context.Context, match func(name string) bool) error
	Event() (Event, error)
}

type Event interface {
	Number() int
}

type PullRequest struct {
	ID        int64
	Number    int
	Title     string
	CreatedAt time.Time
	HeadSHA   string
	// DefaultBranch is the default branch of the repository that the pull request was opened in, which
	// is not always the branch that it will be merged into. Only GetPullRequest sets it.
	DefaultBranch string
	// BaseBranch is the branch that the pull request will be merged into. Only GetPullRequest sets it.
	BaseBranch     string
	MergeableState string
	Labels         []*Label
}

// IsMergeable
// See: https://github.com/octokit/octokit.net/issues/1763
func (p *PullRequest) IsMergeable() bool {
	switch p.MergeableState {
	case "clean", "unstable", "has_hooks":
		return true
	default:
		return false
	}
}

// HasConflicts reports whether the pull request has conflicts with its base branch. GitHub has no
// merge commit of the latest commit then.
func (p *PullRequest) HasConflicts() bool {
	return p.MergeableState == "dirty"
}

func (p *PullRequest) HasLabel(labelName string) bool {
	for _, label := range p.Labels {
		if label.Name == labelName {
			return true
		}
	}
	return false
}

type Label struct {
	Name        string
	Description string
}

type IssueComment struct {
	NodeID string
}

type File struct {
	Name   string
	Status string
}

type Review struct {
	UserLogin string
	State     string
	// CanPush is whether the reviewer has write access to the repository. Anyone can review a
	// pull request in a public repository, but only reviews by people with write access count.
	CanPush bool
	// CommitSHA is the commit that the review was submitted on.
	CommitSHA string
	// SubmittedAt is when the review was submitted.
	SubmittedAt time.Time
}

type Reviews []*Review

// Review states returned by the GitHub API.
const (
	reviewApproved         = "APPROVED"
	reviewChangesRequested = "CHANGES_REQUESTED"
	reviewDismissed        = "DISMISSED"
)

// Approves returns the number of reviewers with write access to the repository whose latest
// review approves the pull request at commit sha, the head of the pull request. An approval of
// an earlier commit does not count, since the reviewer has not seen the commits after it.
// rs must be in chronological order, as ListReviews returns them. As on GitHub, a comment
// does not change a reviewer's approval, while a later change request or a dismissed
// approval withdraws it.
func (rs Reviews) Approves(sha string) int {
	approved := make(map[string]bool, len(rs))
	for _, r := range rs {
		if !r.CanPush || r.UserLogin == "" {
			continue
		}
		switch strings.ToUpper(r.State) {
		case reviewApproved:
			approved[r.UserLogin] = sha != "" && r.CommitSHA == sha
		case reviewChangesRequested, reviewDismissed:
			approved[r.UserLogin] = false
		}
	}
	var num int
	for _, ok := range approved {
		if ok {
			num++
		}
	}
	return num
}

type CommitStatus struct {
	Sha       string
	Status    Status
	TargetURL string
	Desc      string
	Context   string
}

type Artifact struct {
	ID        int64
	Name      string
	CreatedAt time.Time
}

type Artifacts map[string]*Artifact

func (a Artifacts) Get(name string) *Artifact {
	artifact, ok := a[name]
	if !ok {
		return nil
	}
	return artifact
}

type Status int

const (
	ErrorStatus = iota
	FailureStatus
	PendingStatus
	SuccessStatus
)

func (s Status) String() string {
	switch s {
	case ErrorStatus:
		return "error"
	case FailureStatus:
		return "failure"
	case PendingStatus:
		return "pending"
	case SuccessStatus:
		return "success"
	default:
		return ""
	}
}

type github struct {
	cli          *http.Client
	actions      sdk.Actions
	issues       sdk.Issues
	pullRequests sdk.PullRequests
	repositories sdk.Repositories
	reactions    sdk.Reactions
	graphQL      sdk.GraphQL
	owner, repo  string
}

func New(ctx context.Context, token, owner, repo string) (Github, error) {
	v3, err := githubv3.NewClient(
		// Waits out secondary rate limits and fails fast with a detailed error on primary rate limits.
		githubv3.WithTransport(githubRatelimit.New(http.DefaultTransport)),
		githubv3.WithAuthToken(token),
	)
	if err != nil {
		return nil, err
	}
	src := oauth2.StaticTokenSource(
		&oauth2.Token{
			AccessToken: token,
		},
	)
	cli := oauth2.NewClient(ctx, src)
	v4 := githubv4.NewClient(cli)
	return &github{
		cli:          new(http.Client),
		actions:      sdk.NewActions(v3),
		issues:       sdk.NewIssues(v3),
		pullRequests: sdk.NewPullRequests(v3),
		repositories: sdk.NewRepositories(v3),
		reactions:    sdk.NewReactions(v3),
		graphQL:      sdk.NewGraphQL(v4),
		owner:        owner,
		repo:         repo,
	}, nil
}

func (g *github) CreateIssueComment(ctx context.Context, number int, body string) error {
	comment := githubv3.IssueCommentRequest{
		Body: body,
	}
	_, _, err := g.issues.CreateComment(ctx, g.owner, g.repo, number, comment)
	return err
}

func (g *github) HideIssueComment(ctx context.Context, nodeID string) error {
	var mutate struct {
		MinimizeComment struct {
			MinimizedComment struct {
				IsMinimized       githubv4.Boolean
				MinimizedReason   githubv4.String
				ViewerCanMinimize githubv4.Boolean
			}
		} `graphql:"minimizeComment(input:$input)"`
	}
	input := githubv4.MinimizeCommentInput{
		Classifier: githubv4.ReportedContentClassifiersOutdated,
		SubjectID:  nodeID,
	}
	return g.graphQL.Mutate(ctx, &mutate, input, nil)
}

func (g *github) CreateIssueCommentReaction(ctx context.Context, commentID int64, content string) error {
	_, _, err := g.reactions.CreateIssueCommentReaction(ctx, g.owner, g.repo, commentID, content)
	return err
}

func (g *github) CreateLabel(ctx context.Context, name, description, color string) error {
	label := githubv3.CreateIssueLabelRequest{
		Name:        name,
		Description: new(description),
	}
	if color != "" {
		label.Color = new(color)
	}
	_, _, err := g.issues.CreateLabel(ctx, g.owner, g.repo, label)
	return err
}

func (g *github) DeleteLabel(ctx context.Context, label string) error {
	_, err := g.issues.DeleteLabel(ctx, g.owner, g.repo, label)
	return err
}

func (g *github) GetLabel(ctx context.Context, label string) (*Label, error) {
	ghLabel, _, err := g.issues.GetLabel(ctx, g.owner, g.repo, label)
	if err != nil {
		return nil, err
	}
	return &Label{
		Name:        ghLabel.GetName(),
		Description: ghLabel.GetDescription(),
	}, nil
}

// reviewNode is a pull request review as the GraphQL API returns it.
type reviewNode struct {
	Author struct {
		Login string
	}
	State                     string
	AuthorCanPushToRepository bool
	Commit                    struct {
		Oid string
	}
	SubmittedAt githubv4.DateTime
}

// ListReviews returns the submitted reviews of pull request number, oldest first.
// It uses the GraphQL API, which tells whether each reviewer has write access.
func (g *github) ListReviews(ctx context.Context, number int) (Reviews, error) {
	variables := map[string]any{
		"repositoryOwner": githubv4.String(g.owner),
		"repositoryName":  githubv4.String(g.repo),
		"number":          githubv4.Int(number),    // #nosec G115
		"reviewsCursor":   (*githubv4.String)(nil), // Null after argument to get first page.
	}
	reviews := make(Reviews, 0, 10)
	for {
		var q struct {
			Repository struct {
				PullRequest struct {
					Reviews struct {
						Nodes    []reviewNode
						PageInfo struct {
							EndCursor   githubv4.String
							HasNextPage bool
						}
					} `graphql:"reviews(first: 100, after: $reviewsCursor)"`
				} `graphql:"pullRequest(number: $number)"`
			} `graphql:"repository(owner: $repositoryOwner, name: $repositoryName)"`
		}
		if err := g.graphQL.Query(ctx, &q, variables); err != nil {
			return nil, err
		}
		for _, node := range q.Repository.PullRequest.Reviews.Nodes {
			reviews = append(reviews, &Review{
				UserLogin:   node.Author.Login,
				State:       node.State,
				CanPush:     node.AuthorCanPushToRepository,
				CommitSHA:   node.Commit.Oid,
				SubmittedAt: node.SubmittedAt.Time,
			})
		}
		pageInfo := q.Repository.PullRequest.Reviews.PageInfo
		if !pageInfo.HasNextPage {
			break
		}
		variables["reviewsCursor"] = githubv4.NewString(pageInfo.EndCursor)
	}
	// Approves relies on the order, so do not depend on the order of the API.
	slices.SortStableFunc(reviews, func(a, b *Review) int {
		return a.SubmittedAt.Compare(b.SubmittedAt)
	})
	return reviews, nil
}

type Comment struct {
	ID         string
	DatabaseID int64
	Body       string
	Author     struct {
		Login string
	}
	CreatedAt         string
	IsMinimized       bool
	ViewerCanMinimize bool
}

func (g *github) ListPullRequestComments(ctx context.Context, number int) ([]*Comment, error) {
	var q struct {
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
		"repositoryOwner": githubv4.String(g.owner),
		"repositoryName":  githubv4.String(g.repo),
		"issueNumber":     githubv4.Int(number),    // #nosec G115
		"commentsCursor":  (*githubv4.String)(nil), // Null after argument to get first page.
	}
	var comments []*Comment
	for {
		if err := g.graphQL.Query(ctx, &q, variables); err != nil {
			return nil, err
		}
		comments = append(comments, q.Repository.PullRequest.Comments.Nodes...)
		if !q.Repository.PullRequest.Comments.PageInfo.HasNextPage {
			break
		}
		variables["commentsCursor"] = githubv4.NewString(q.Repository.PullRequest.Comments.PageInfo.EndCursor)
	}
	return comments, nil
}

func (g *github) ListPullRequestsByLabel(ctx context.Context, label string, limit int) ([]*PullRequest, error) {
	var (
		list []*PullRequest
		page int
	)
	for {
		pullRequests, nextPage, err := g.listPullRequests(ctx, page)
		if err != nil {
			return nil, err
		}
		for _, pullRequest := range pullRequests {
			for _, prLabel := range pullRequest.Labels {
				if label != prLabel.GetName() {
					continue
				}
				labels := make([]*Label, len(pullRequest.Labels))
				for i, l := range pullRequest.Labels {
					labels[i] = &Label{
						Name:        l.GetName(),
						Description: l.GetDescription(),
					}
				}
				pr := &PullRequest{
					ID:             pullRequest.GetID(),
					Number:         pullRequest.GetNumber(),
					Title:          pullRequest.GetTitle(),
					CreatedAt:      pullRequest.GetCreatedAt().Time,
					HeadSHA:        pullRequest.GetHead().GetSHA(),
					MergeableState: pullRequest.GetMergeableState(),
					Labels:         labels,
				}
				list = append(list, pr)
				break
			}
			if len(list) >= limit {
				return list, nil
			}
		}
		if nextPage == 0 {
			break
		}
		page = nextPage
	}
	return list, nil
}

func (g *github) FindPullRequestByLabel(ctx context.Context, label string) (*PullRequest, error) {
	var page int
	for {
		pullRequests, nextPage, err := g.listPullRequests(ctx, page)
		if err != nil {
			return nil, err
		}
		for _, pullRequest := range pullRequests {
			for _, prLabel := range pullRequest.Labels {
				if label != prLabel.GetName() {
					continue
				}
				labels := make([]*Label, len(pullRequest.Labels))
				for i, l := range pullRequest.Labels {
					labels[i] = &Label{
						Name:        l.GetName(),
						Description: l.GetDescription(),
					}
				}
				pr := &PullRequest{
					ID:             pullRequest.GetID(),
					Number:         pullRequest.GetNumber(),
					Title:          pullRequest.GetTitle(),
					CreatedAt:      pullRequest.GetCreatedAt().Time,
					HeadSHA:        pullRequest.GetHead().GetSHA(),
					MergeableState: pullRequest.GetMergeableState(),
					Labels:         labels,
				}
				return pr, nil
			}
		}
		if nextPage == 0 {
			break
		}
		page = nextPage
	}
	return nil, ErrNotFound
}

func (g *github) listPullRequests(ctx context.Context, page int) ([]*githubv3.PullRequest, int, error) {
	opt := &githubv3.PullRequestListOptions{
		State:     "open",
		Sort:      "created",
		Direction: "asc",
		ListOptions: githubv3.ListOptions{
			Page:    page,
			PerPage: 100,
		},
	}
	pullRequests, resp, err := g.pullRequests.List(ctx, g.owner, g.repo, opt)
	if err != nil {
		return nil, 0, err
	}
	return pullRequests, resp.NextPage, nil
}

func (g *github) AddPullRequestLabels(ctx context.Context, number int, labels []string) error {
	_, _, err := g.issues.AddLabelsToIssue(ctx, g.owner, g.repo, number, labels)
	return err
}

func (g *github) ListFiles(ctx context.Context, number int) ([]string, error) {
	var (
		page  int
		files []string
	)
	for {
		resp, err := g.listFiles(ctx, number, page)
		if err != nil {
			return nil, err
		}
		files = append(files, changedFiles(resp.commitFiles)...)
		if resp.nextPage == 0 {
			break
		}
		page = resp.nextPage
	}
	return files, nil
}

type listFileResp struct {
	commitFiles []*githubv3.CommitFile
	nextPage    int
}

func (g *github) listFiles(ctx context.Context, number, page int) (*listFileResp, error) {
	operation := func() (*listFileResp, error) {
		opt := &githubv3.ListOptions{
			Page:    page,
			PerPage: 100,
		}
		commitFiles, resp, err := g.pullRequests.ListFiles(ctx, g.owner, g.repo, number, opt)
		if err != nil {
			// Referenced the implementation of Atlantis.
			if IsErrNotFound(err) {
				return nil, err
			}
			return nil, backoff.Permanent(err)
		}
		return &listFileResp{
			commitFiles: commitFiles,
			nextPage:    resp.NextPage,
		}, nil
	}
	return backoff.Retry(ctx, operation,
		backoff.WithBackOff(backoff.NewExponentialBackOff()),
		backoff.WithMaxTries(5),
	)
}

func (g *github) CreateCommitStatus(ctx context.Context, commitStatus *CommitStatus) error {
	repoStatus := githubv3.RepoStatus{
		State:       new(commitStatus.Status.String()),
		TargetURL:   new(commitStatus.TargetURL),
		Description: new(commitStatus.Desc),
		Context:     new(commitStatus.Context),
	}
	_, _, err := g.repositories.CreateStatus(ctx, g.owner, g.repo, commitStatus.Sha, repoStatus)
	return err
}

// changedFiles returns the names of files, and the previous ones of those that were renamed.
func changedFiles(files []*githubv3.CommitFile) []string {
	names := make([]string, 0, len(files))
	for _, file := range files {
		names = append(names, file.GetFilename())
		if file.GetStatus() == "renamed" {
			names = append(names, file.GetPreviousFilename())
		}
	}
	return names
}

func (g *github) GetPullRequest(ctx context.Context, number int) (*PullRequest, error) {
	pr, err := g.getPullRequest(ctx, number)
	if err != nil {
		return nil, err
	}
	labels := make([]*Label, len(pr.Labels))
	for i, label := range pr.Labels {
		labels[i] = &Label{
			Name:        label.GetName(),
			Description: label.GetDescription(),
		}
	}
	pullRequest := &PullRequest{
		ID:             pr.GetID(),
		Number:         pr.GetNumber(),
		Title:          pr.GetTitle(),
		CreatedAt:      pr.GetCreatedAt().Time,
		HeadSHA:        pr.GetHead().GetSHA(),
		DefaultBranch:  pr.GetBase().GetRepo().GetDefaultBranch(),
		BaseBranch:     pr.GetBase().GetRef(),
		MergeableState: pr.GetMergeableState(),
		Labels:         labels,
	}
	return pullRequest, nil
}

func (g *github) getPullRequest(ctx context.Context, number int) (*githubv3.PullRequest, error) {
	operation := func() (*githubv3.PullRequest, error) {
		pr, _, err := g.pullRequests.Get(ctx, g.owner, g.repo, number)
		if err != nil {
			// Referenced the implementation of Atlantis.
			if IsErrNotFound(err) {
				return nil, err
			}
			return nil, backoff.Permanent(err)
		}
		return pr, nil
	}
	return backoff.Retry(ctx, operation,
		backoff.WithBackOff(backoff.NewExponentialBackOff()),
		backoff.WithMaxTries(5),
	)
}

// maxComparedFiles is the number of files that GitHub lists at most when it compares commits.
const maxComparedFiles = 300

// BranchChanges is what a branch has that a commit does not.
type BranchChanges struct {
	// HasCommit is whether the branch has the commit. It does not have the head of a pull request, or a
	// commit that a force push removed.
	HasCommit bool
	// Files are the files that the branch changed since it had the commit, or since the commit branched
	// off from it.
	Files []string
	// IsComplete is false if there may be more files, because GitHub does not list all of them.
	IsComplete bool
}

// ListBranchChanges returns the changes of branch since commit. The error is ErrNotFound if GitHub does
// not know the commit or the branch.
func (g *github) ListBranchChanges(ctx context.Context, commit, branch string) (*BranchChanges, error) {
	// Pages are about the commits. The first one has all files, whatever its size.
	opts := &githubv3.ListOptions{PerPage: 1}
	comparison, _, err := g.repositories.CompareCommits(ctx, g.owner, g.repo, commit, "refs/heads/"+branch, opts)
	if IsErrNotFound(err) {
		return nil, fmt.Errorf("compare %s with the branch %s: %w", commit, branch, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	return &BranchChanges{
		HasCommit:  slices.Contains([]string{"ahead", "identical"}, comparison.GetStatus()),
		Files:      changedFiles(comparison.Files),
		IsComplete: len(comparison.Files) < maxComparedFiles,
	}, nil
}

// GetFile returns the content of a file at the latest commit of branch. path is relative to the root
// of the repository. The error is ErrNotFound when the branch does not have the file.
func (g *github) GetFile(ctx context.Context, path, branch string) ([]byte, error) {
	opts := &githubv3.RepositoryContentGetOptions{
		// The full name, since GitHub would also take a short one for a tag.
		Ref: "refs/heads/" + branch,
	}
	file, _, _, err := g.repositories.GetContents(ctx, g.owner, g.repo, path, opts)
	if IsErrNotFound(err) {
		return nil, fmt.Errorf("%s on the branch %s: %w", path, branch, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	if file == nil {
		return nil, fmt.Errorf("%s on the branch %s: %w", path, branch, errNotFile)
	}
	content, err := file.GetContent()
	if err != nil {
		return nil, fmt.Errorf("%s on the branch %s: %w", path, branch, err)
	}
	return []byte(content), nil
}

// CanPush reports whether the user login has write access to the repository. In a public repository,
// everyone has read access. GitHub Apps are not users, so GitHub reports no access for their bots.
func (g *github) CanPush(ctx context.Context, login string) (bool, error) {
	if login == "" {
		return false, nil
	}
	level, _, err := g.repositories.GetPermissionLevel(ctx, g.owner, g.repo, login)
	if IsErrNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// GitHub maps every other role to one of these: maintain to write, triage to read, and a custom
	// role to the one it is based on.
	switch level.GetPermission() {
	case "admin", "write":
		return true, nil
	default:
		return false, nil
	}
}

func (g *github) MultiGetArtifactsByNames(ctx context.Context, names []string) (Artifacts, error) {
	var page int
	ret := make(Artifacts, len(names))
	for {
		artifacts, nextPage, err := g.listArtifacts(ctx, "", page)
		if err != nil {
			return nil, err
		}
		for _, artifact := range artifacts {
			if !slices.Contains(names, artifact.GetName()) {
				continue
			}
			if !uploadedByThisRepository(artifact) {
				continue
			}
			name := artifact.GetName()
			data, ok := ret[name]
			if !ok {
				ret[name] = &Artifact{
					ID:        artifact.GetID(),
					Name:      artifact.GetName(),
					CreatedAt: artifact.GetCreatedAt().Time,
				}
				continue
			}
			// latest artifact data
			if data.ID < artifact.GetID() {
				ret[name] = &Artifact{
					ID:        artifact.GetID(),
					Name:      artifact.GetName(),
					CreatedAt: artifact.GetCreatedAt().Time,
				}
			}
		}
		if nextPage == 0 {
			break
		}
		page = nextPage
	}
	return ret, nil
}

// uploadedByThisRepository reports whether artifact was uploaded by a workflow run of this
// repository's own code. Runs for pull requests from forks upload their artifacts into this
// repository too, under any name and with the fork as their head repository. Anyone can
// open such a pull request, so their artifacts must never be taken for plan files.
// An artifact without its run's repositories is not trusted either.
func uploadedByThisRepository(artifact *githubv3.Artifact) bool {
	run := artifact.GetWorkflowRun()
	if run == nil || run.RepositoryID == nil || run.HeadRepositoryID == nil {
		return false
	}
	return run.GetRepositoryID() == run.GetHeadRepositoryID()
}

// listArtifacts returns a page of the artifacts named name, or of all artifacts when name is "".
func (g *github) listArtifacts(ctx context.Context, name string, page int) ([]*githubv3.Artifact, int, error) {
	opts := &githubv3.ListArtifactsOptions{
		ListOptions: githubv3.ListOptions{
			Page:    page,
			PerPage: 100,
		},
	}
	if name != "" {
		opts.Name = new(name)
	}
	listArtifacts, resp, err := g.actions.ListArtifacts(ctx, g.owner, g.repo, opts)
	if err != nil {
		return nil, 0, err
	}
	return listArtifacts.Artifacts, resp.NextPage, nil
}

func (g *github) DownloadArtifact(ctx context.Context, id int64, file io.Writer) error {
	const maxRedirects = 3
	url, _, err := g.actions.DownloadArtifact(ctx, g.owner, g.repo, id, maxRedirects)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url.String(), nil)
	if err != nil {
		return err
	}
	resp, err := g.cli.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: %d", errUnexpectedStatus, resp.StatusCode)
	}
	_, err = io.Copy(file, resp.Body)
	return err
}

// DeleteArtifactsByNames deletes the artifacts that have one of names. It asks GitHub only for
// those, so it is cheap in a repository with many artifacts.
func (g *github) DeleteArtifactsByNames(ctx context.Context, names []string) error {
	for _, name := range names {
		if err := g.deleteArtifacts(ctx, name, func(s string) bool { return s == name }); err != nil {
			return err
		}
	}
	return nil
}

// DeleteArtifacts deletes the artifacts whose name match accepts. It goes through all artifacts
// of the repository, since GitHub finds artifacts only by their exact name.
func (g *github) DeleteArtifacts(ctx context.Context, match func(name string) bool) error {
	return g.deleteArtifacts(ctx, "", match)
}

// deleteArtifacts deletes the artifacts that listArtifacts returns for name and match accepts.
func (g *github) deleteArtifacts(ctx context.Context, name string, match func(name string) bool) error {
	// List every page before deleting anything: a deletion moves the artifacts after it to
	// earlier pages, and those that move to a page that was already read would be missed.
	var (
		page int
		ids  []int64
	)
	for {
		artifacts, nextPage, err := g.listArtifacts(ctx, name, page)
		if err != nil {
			return err
		}
		for _, artifact := range artifacts {
			// An artifact is listed twice when another one is uploaded in the meantime.
			if id := artifact.GetID(); match(artifact.GetName()) && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		if nextPage == 0 {
			break
		}
		page = nextPage
	}
	for _, id := range ids {
		// It may be gone already, for example because it expired.
		if _, err := g.actions.DeleteArtifact(ctx, g.owner, g.repo, id); err != nil && !IsErrNotFound(err) {
			return err
		}
	}
	return nil
}
