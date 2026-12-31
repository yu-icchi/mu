# mu

English | [日本語](docs/README.ja.md)

Terraform pull request automation that runs entirely on GitHub Actions.

mu plans your Terraform changes when a pull request is opened, posts the plan as a comment, and applies exactly that plan when someone comments `mu apply`. There is no server to host: state about plans and locks lives in GitHub itself (Actions artifacts, labels, comments and commit statuses).

- [Features](#features)
- [How it works](#how-it-works)
- [Quick start](#quick-start)
- [Workflow](#workflow)
- [Configuration file](#configuration-file)
- [Commands](#commands)
- [Locks](#locks)
- [Results](#results)
- [Action inputs and outputs](#action-inputs-and-outputs)
- [Encrypting plan files](#encrypting-plan-files)
- [Masking sensitive values](#masking-sensitive-values)
- [Security](#security)
- [Limitations](#limitations)
- [Troubleshooting](#troubleshooting)
- [Development](#development)

## Features

- **Auto plan**: runs `terraform plan` for the projects whose files changed, each time the pull request is opened or updated.
- **Comment commands**: `mu plan`, `mu apply`, `mu unlock`, `mu import`, `mu state rm` and `mu help` from pull request comments, by people with write access to the repository.
- **Apply what was reviewed**: the plan file is saved as an Actions artifact, and `mu apply` applies that file instead of planning again. It applies only plans of the latest commit of the pull request, and none that the base branch has made outdated.
- **Project locks**: while a pull request holds a project, other pull requests cannot plan or apply it.
- **Readable results**: plan and apply results are posted as comments with a colored diff. Outdated result comments are minimized, and long output is split across several comments.
- **Commit statuses** per project and command, and the full Terraform log in the job summary.
- **Merge only after the apply** (optional): make the `mu/apply` status required in branch protection. `mu apply` still runs while only this status blocks the merge.
- **Required approvals** before `mu apply`, per project, counted from people with write access on the latest commit.
- **Encrypted plan files** (optional): with a shared key in an environment variable, plan files are encrypted before they are uploaded as artifacts.
- **Masks** (optional): known secrets and patterns are replaced with `***` in comments, the job summary and the log.
- **Terraform version per project**, installed automatically.

## How it works

```
 pull request opened / updated
        │
        ▼
 auto plan ──► plan comment + plan file saved as an artifact + project locked
        │
        ▼
 review the plan, comment "mu apply"
        │
        ▼
 apply the saved plan ──► apply comment, plan file deleted
        │
        ▼
 pull request merged or closed ──► lock released, remaining plan files deleted
```

1. When a pull request is opened, reopened or receives new commits, mu finds the projects in the [configuration file](#configuration-file) that have `plan.auto: true` and whose `plan.paths` match the changed files, and runs `terraform init` and `terraform plan` for each.
2. Each plan is posted as a pull request comment, the plan file is uploaded as an Actions artifact, and the project is locked to this pull request.
3. Comment `mu apply` to apply the saved plan files of the latest commit. On success, they are deleted.
4. When the pull request is closed (merged or not), mu releases its locks and deletes the plan files that are left.

You can also run `mu plan` from a comment at any time, for example for projects without `plan.auto`, or to pass extra variables.

## Quick start

1. Add a configuration file, for example `.github/mu.yaml`:

   ```yaml
   version: 1
   projects:
     - name: production
       dir: terraform/production
       plan:
         auto: true
         paths:
           - "**/*.tf"
           - "**/*.tfvars"
           - ".terraform.lock.hcl"
   ```

2. Add the workflow below as `.github/workflows/mu.yaml`, and give the job access to your cloud credentials (see [Workflow](#workflow)).
3. Merge both files, then open a pull request that changes `terraform/production`. mu comments the plan. Comment `mu apply` to apply it.

## Workflow

```yaml
name: mu
on:
  pull_request:
    types: ["opened", "synchronize", "reopened", "closed"]
  issue_comment:
    types: ["created"]

jobs:
  mu:
    name: terraform
    # Pull request events, and comments on pull requests from trusted users only (see "Security").
    if: >-
      github.event_name == 'pull_request' ||
      (github.event.issue.pull_request &&
       contains(fromJSON('["OWNER", "MEMBER", "COLLABORATOR"]'), github.event.comment.author_association))
    runs-on: ubuntu-latest
    timeout-minutes: 180
    permissions:
      contents: write
      pull-requests: write
      issues: write
      statuses: write # commit statuses
      checks: read # find out what blocks the merge before `mu apply`
      actions: write # find, download and delete plan artifacts, also for `mu plan`
    steps:
      - name: "Checkout pull_request"
        if: github.event_name == 'pull_request'
        uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
      - name: "Checkout issue_comment"
        if: github.event.issue.pull_request
        uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          ref: refs/pull/${{ github.event.issue.number }}/merge

      # Set up credentials for your Terraform providers and backend here,
      # e.g. with OIDC (add `id-token: write` to the permissions above).

      - name: "mu"
        id: mu
        uses: yu-icchi/mu@v0
        with:
          config_path: .github/mu.yaml
```

Notes:

- Both triggers are needed: `pull_request` for auto plans and for releasing locks on close, and `issue_comment` for comment commands. The `closed` type is what releases the locks.
- For comments, check out `refs/pull/<number>/merge` as above. An `issue_comment` workflow otherwise checks out the default branch. `mu plan` comments fail unless the checked-out commit is the latest commit of the pull request or a merge of it (see [`mu plan`](#mu-plan)).
- The mu step does nothing for events it does not handle, for example comments that are not mu commands, so the job can run for every comment.
- Terraform is downloaded from releases.hashicorp.com unless you set `terraform.exec_path`.
- Use `yu-icchi/mu@v0` to follow the latest `v0.x.y` release, or pin an exact tag such as `yu-icchi/mu@v0.0.14` or a commit SHA.

## Configuration file

The configuration file lists your Terraform projects. A project is a directory where mu runs Terraform, optionally with a workspace.

```yaml
version: 1
projects:
  - name: production
    dir: terraform/production
    workspace: default
    terraform:
      version: 1.9.8
      vars:
        - "environment=production"
      var_files:
        - production.tfvars
      backend_config:
        bucket: my-terraform-state
        key: production/terraform.tfstate
    plan:
      auto: true
      paths:
        - "**"
        - "!**/*.md"
    apply:
      require_approvals: 1
    lock_label_color: "d93f0b"

  - name: staging
    dir: terraform/staging
    terraform:
      backend_config_path: staging.backend.hcl
    plan:
      auto: true
      paths:
        - "**/*.tf"
        - ".terraform.lock.hcl"
```

### Reference

| Key | Required | Default | Description |
|---|---|---|---|
| `version` | yes | | Configuration format version. Must be `1`. |
| `projects` | yes | | List of projects. |
| `projects[].name` | yes | | Unique project name, used with `-p` and in label and artifact names. |
| `projects[].dir` | yes | | Directory of the Terraform root module, relative to the repository root. All Terraform commands run here. |
| `projects[].workspace` | | `default` | Terraform workspace. Selected after `terraform init`, and created if it does not exist. |
| `projects[].terraform.version` | | `default_terraform_version` input (`latest`) | Terraform version to install: an exact version such as `1.9.8`, or `latest`. Ranges such as `~> 1.9` are not supported. |
| `projects[].terraform.exec_path` | | | Path to a Terraform binary to use instead of installing one. If `terraform.version` is also set, mu fails when the binary reports a different version. |
| `projects[].terraform.vars` | | | Variables passed as `-var` to `plan` and `import`, as `key=value`. |
| `projects[].terraform.var_files` | | | Files passed as `-var-file` to `plan` and `import`, relative to `dir`. |
| `projects[].terraform.backend_config_path` | | | File passed as `-backend-config` to `init`, relative to `dir`. |
| `projects[].terraform.backend_config` | | | Map passed to `init` as `-backend-config=key=value`. |
| `projects[].plan.paths` | yes | | Patterns of files that belong to the project, relative to `dir`. See [Path patterns](#path-patterns). At least one is required. |
| `projects[].plan.auto` | | `false` | Plan automatically when matching files change in a pull request. |
| `projects[].apply.require_approvals` | | `0` | Number of approving reviews required before `mu apply` runs for this project. Only the latest review of each reviewer with write access to the repository counts, and only if it approves the latest commit of the pull request. Read from the default branch, see [Apply conditions](#apply-conditions). |
| `projects[].apply.require_mergeable` | | `true` | Whether `mu apply` runs for this project only when GitHub allows merging the pull request. A pull request with conflicts is never applied. Read from the default branch, see [Apply conditions](#apply-conditions). |
| `projects[].apply.require_undiverged` | | `true` | Whether `mu apply` refuses a plan of this project if the base branch changed the project after the plan. Read from the default branch, see [Apply conditions](#apply-conditions). |
| `projects[].lock_label_color` | | random | Color of the project's lock label, as a hex code without `#`, e.g. `d93f0b`. |

When `backend_config` or `backend_config_path` is set, `terraform init` also runs with `-reconfigure`.

mu checks the file before it runs Terraform, and fails with `invalid config` when a required key is missing, a key is not in this table (for example a typo such as `require_approval`), two projects have the same name, a pattern in `plan.paths` is not valid, or a Terraform version is not exact.

### Path patterns

`plan.paths` uses the same pattern syntax as `.dockerignore`, relative to the project's `dir`:

| Pattern | Matches |
|---|---|
| `*.tf` | `.tf` files directly in `dir`, not in subdirectories |
| `**/*.tf` | `.tf` files in `dir` and all of its subdirectories |
| `*.tf*` | `.tf`, `.tfvars` and similar files directly in `dir`, but not `.terraform.lock.hcl` |
| `.terraform.lock.hcl` | the dependency lock file of the project |
| `**` | every file in `dir` |
| `!**/*.md` | excludes Markdown files matched by earlier patterns |

Patterns are matched against the files changed in the pull request. Later patterns take precedence, so put exclusions (`!`) after the patterns they narrow.

Unless you use `**`, list `.terraform.lock.hcl` too. Otherwise a pull request that only updates providers is not planned.

### Apply conditions

`mu apply` takes the settings under `apply`, such as `require_approvals`, from the configuration file on the default branch of the repository. Otherwise a pull request could lower the number of approvals that it needs itself. A change of these settings takes effect once it is merged into the default branch, also for pull requests into other branches. All other settings come from the configuration file of the pull request.

- The configuration file must exist on the default branch, at the path in `config_path`. Until it is merged there, `mu apply` applies nothing.
- A project is found on the default branch by its `name`, `dir` and `workspace` together. If the pull request adds a project or changes one of these, the project needs as many approvals as the strictest project on the default branch, or its own `require_approvals` if that is higher. In the same way, it needs a mergeable pull request if any project on the default branch or its own `require_mergeable` asks for that. The same goes for `require_undiverged`.

With `require_mergeable`, `mu apply` runs only when the merge state that GitHub reports is `clean`, `unstable` or `has_hooks`. If it is `blocked`, mu looks for the reasons. It goes on when the only one is that a required `mu/apply` status has not succeeded, since only `mu apply` can change that (see [Merge only after the apply](#merge-only-after-the-apply)). Otherwise it comments the reasons, such as missing reviews or checks, and applies nothing.

With `require_undiverged`, `mu apply` does not apply a plan that was made before the base branch changed the project, for example because another pull request was merged. What would be applied is then not what will be merged. mu comments the changed files and asks you to run `mu plan` again.

- Only files that match `plan.paths` count, so most merges into the base branch do not matter. If a project uses files outside its `dir`, such as shared modules, add them to `plan.paths`, e.g. `../modules/**`. Changes of the configuration file itself do not count.
- mu saves the commit of the base branch together with the plan. If the workflow checks out the head of the pull request instead of `refs/pull/<number>/merge`, plans do not have the later changes of the base branch at all. In that case, merge the base branch into the pull request, or rebase it.
- This needs `git` when the project is planned. Without it, mu logs a warning, and `mu apply` applies the plan without the check.

### Environment variables

`${NAME}` and `$NAME` in the configuration file are replaced with environment variables of the mu step before the file is parsed. Undefined variables become empty strings.

```yaml
- name: mu
  uses: yu-icchi/mu@v0
  env:
    TERRAFORM_VERSION: 1.9.8
```

```yaml
terraform:
  version: ${TERRAFORM_VERSION}
```

This replacement applies to the whole file, so avoid a literal `$` in values.

## Commands

Comment on a pull request:

```
mu <command> [flags] [-- terraform flags]
```

- The comment must start with `mu <command>` and be a single line.
- Only people with write access to the repository can run commands, except `mu help`. Anyone else gets a reply that the command was not run, and the job fails. Bots of GitHub Apps count as people without write access. To run commands from another tool, comment with the token of a user who has write access.
- Flags for mu come first. Flags after `--` are passed to Terraform. Arguments are split like a shell command, so quote values that contain spaces.
- `plan`, `apply` and `unlock` are enabled by default. Enable `import` and `state` with the [`allow_commands`](#inputs) input. `help` is always available.
- mu reacts to the comment (👍 by default) when it picks up the command.

| Command | Description |
|---|---|
| `mu plan [-p PROJECT] [-w WORKSPACE] [-- TERRAFORM_FLAGS]` | Plan the changed projects, or only `PROJECT`. |
| `mu apply [-p PROJECT] [-w WORKSPACE]` | Apply the saved plans of the changed projects, or only `PROJECT`. |
| `mu unlock [-p PROJECT] [-w WORKSPACE] [--force-unlock LOCK_ID]` | Release mu's locks and delete saved plans. Optionally force-unlock the Terraform state. |
| `mu import [-p PROJECT] [-w WORKSPACE] ADDRESS ID [-- TERRAFORM_FLAGS]` | Run `terraform import` in one project. |
| `mu state [-p PROJECT] [-w WORKSPACE] rm ADDRESS... [-- -dry-run]` | Run `terraform state rm` in one project. |
| `mu help` | Show the usage. |

What the pull request needs before a command runs:

| Command | Condition |
|---|---|
| `mu plan` | No conflicts with the base branch. It also runs on drafts and before the reviews, so that reviewers can see the plan. |
| `mu apply` | No conflicts, and the [apply conditions](#apply-conditions) of each project. By default, GitHub has to allow merging the pull request. |
| `mu import`, `mu state rm` | GitHub allows merging the pull request. A required `mu/apply` status does not count here either. |
| `mu unlock`, `mu help` | None. |

Choosing the target projects:

- Without `-p`, a command targets every project whose `plan.paths` match the files changed in the pull request, whether or not `plan.auto` is set.
- `-p PROJECT` (or `-project`) targets the project with that name.
- `-w WORKSPACE` (or `-workspace`) narrows the targets down to the projects in that workspace, e.g. `mu apply -w staging` applies only the changed projects whose `workspace` is `staging`. `-w default` also matches projects without `workspace`.

`plan` and `apply` skip a target project unless the pull request changes it: a changed file matches its `plan.paths` or is under its `dir`. This holds for projects named with `-p` too.

### `mu plan`

```
mu plan
mu plan -p production
mu plan -p production -- -var image_tag=v1.2.3 -var-file=extra.tfvars
mu plan -p production -- -destroy
mu plan -w staging
```

Runs `terraform init` and `terraform plan` and saves the plan file as an artifact named after the project and the commit. It replaces an earlier plan of the same project and commit.

When several projects are planned and one fails, mu still plans the others and saves their plans, and then fails the job. This also applies to auto plans.

Terraform flags after `--`:

| Flag | Description |
|---|---|
| `-var KEY=VALUE` | Added after the `terraform.vars` of the project. Can be repeated. |
| `-var-file FILE` | Added after the `terraform.var_files` of the project, relative to `dir`. Can be repeated. |
| `-destroy` | Create a destroy plan. |

Projects with `plan.auto: true` are planned again on every push. For other projects, run `mu plan` again after pushing new commits, since `mu apply` does not apply plans of earlier commits.

If new commits are pushed after the comment, the workflow may have checked out the code before them. mu then plans nothing and asks you to run `mu plan` again, so that a plan of older code is never saved as the plan of the latest commit. The check uses `git`. If `git` is not installed, for example in a container job, mu logs a warning and plans without the check.

### `mu apply`

```
mu apply
mu apply -p production
mu apply -w staging
```

For each target project, mu checks whether the pull request can be merged and has the required approvals (see [Apply conditions](#apply-conditions)), downloads the saved plan file and runs `terraform apply` with it. Only plans of the latest commit of the pull request are applied. If there is none, for example because new commits were pushed after the plan or because it was already applied, mu asks you to run `mu plan`. By default, a plan is not applied either if the base branch has changed the project since. If only some of the projects have a plan, mu applies those and comments which projects it skipped.

Projects are applied one by one, and mu stops at the first failure. The plan files of the projects that were applied are deleted. Those of the others are kept, so `mu apply` can go on with them once the problem is solved. If Terraform reports that a saved plan is stale, because the failed apply already changed something, run `mu plan` again.

The lock is kept after the apply and released when the pull request is closed. Merge the pull request after applying, or run `mu unlock` if you do not merge it.

### `mu unlock`

```
mu unlock
mu unlock -p production
mu unlock -p production --force-unlock 6f3c1e2a-0000-0000-0000-000000000000
```

Releases this pull request's locks on the target projects, deletes their saved plans, and removes the [in-progress label](#run-lock) of the pull request, also when there is no target project.

Without `-p`, the targets are the projects whose `plan.paths` match the changed files, plus every project this pull request holds a lock on, so that no lock is left behind. mu runs the same unlock when the pull request is closed.

`mu unlock` runs whatever the state of the pull request is, also when it has conflicts.

`--force-unlock LOCK_ID` also runs `terraform force-unlock LOCK_ID` to release a Terraform **state** lock, for example after a cancelled run. It works on exactly one project, so add `-p` when several projects match.

### `mu import`

```
mu import -p production aws_s3_bucket.logs my-log-bucket
mu import -p production 'aws_iam_user.users["alice"]' alice -- -var-file=extra.tfvars
```

Runs `terraform import ADDRESS ID` in one project. Requirements:

- `import` is listed in `allow_commands`.
- Exactly one project is targeted. Use `-p` when several match.
- The project has a saved plan of the latest commit, so run `mu plan` first.

`-var` and `-var-file` after `--` work as in `mu plan`. The state changes, so the saved plan is deleted afterwards. Run `mu plan` again before `mu apply`.

### `mu state rm`

```
mu state -p production rm aws_s3_bucket.logs
mu state -p production rm aws_s3_bucket.logs aws_s3_bucket.assets -- -dry-run
```

Runs `terraform state rm` for each address in one project. `state` must be listed in `allow_commands`, and exactly one project must be targeted. Pass `-- -dry-run` to only show what would be removed. If an address fails, mu still tries the others, comments the result of each, and then fails the job.

## Locks

### Project lock

When a pull request plans or applies a project, mu creates the label `mu_lock_<project>` (described as `PR: #<number>`) and adds it to the pull request. While the label exists, `plan`, `apply`, `import` and `state rm` on that project from **other** pull requests fail with:

> 🔒 **Plan Failed** This project is currently locked by PR: #12

This keeps two pull requests from changing the same infrastructure at the same time. The lock is released when:

- the pull request is closed or merged
- `mu unlock` is run on the pull request
- the `mu_lock_<project>` label is deleted by hand

### Run lock

Only one mu command runs at a time per pull request. While a command runs, the pull request has the label `mu_in_progress_<number>`, and other commands on the same pull request are rejected with a comment. The label is removed when the command finishes, also when the run is cancelled. GitHub stops a cancelled run after about 10 seconds, though. If Terraform needs longer than that to stop, the label stays, so delete it or comment `mu unlock`. A state lock can be left in the same way, see [Troubleshooting](#troubleshooting).

## Results

### Pull request comments

Each plan and apply posts a comment with the project, directory and workspace, the summary line from Terraform and any warnings. Plan comments also show the changes as a colored diff and the commands to run next. Failures are posted with the error output.

When a new result is posted, mu minimizes its earlier plan, apply and init comments in the pull request, so only the latest results stay expanded. Output that does not fit in one comment is split across several.

### Commit statuses

mu sets a commit status on the head commit of the pull request for each project and command, linking to the workflow run:

- `mu/plan: <project>`: the plan summary, e.g. `Plan: 1 to add, 0 to change, 0 to destroy.`
- `mu/apply: <project>`: `Apply succeeded.` It is pending from the plan until the apply. A plan without changes sets it to `No changes to apply.`, since there is nothing to do.
- `mu/apply`: the overall status, e.g. `1 of 2 projects applied.` It succeeds when every project that `mu apply` without `-p` targets is applied or has no changes, and also when the pull request changes no project. This includes projects without `plan.auto`, which need a `mu plan` first.

mu sets the `mu/apply` statuses only if `apply` is in [`allow_commands`](#inputs). They belong to a commit, so they start over when new commits are pushed. `mu import` and `mu state rm` set them back to pending too, since the project has to be planned again.

### Merge only after the apply

To keep pull requests from being merged before their changes are applied, make the status `mu/apply` required for the branch, in a branch protection rule or a ruleset. Choose GitHub Actions as its source. If GitHub does not offer the status yet, open a pull request first, so that mu sets it once.

- Require only `mu/apply`, not the statuses of the projects. A pull request that does not change a project never gets its status, and could not be merged.
- `mu apply` still runs, because it ignores its own statuses when it checks whether the pull request can be merged. For that, the job needs the permission `checks: read`, as in the [workflow](#workflow) above.
- Pull requests that were opened before mu set this status get it with the next push or `mu plan`. The same goes for pull requests from forks, whose auto plan has a read-only token: comment `mu plan`.
- Projects come from the configuration file of the pull request. Review changes of that file: a pull request that removes a project from it does not have to apply it.
- This prevents mistakes, not misuse. People with write access can set commit statuses themselves.

### Job summary

The full Terraform output of each command is written to the job summary of the workflow run. Set `disable_summary_log: true` to turn this off. Values in [`MU_MASKS`](#masking-sensitive-values) are masked there too.

## Action inputs and outputs

### Inputs

| Input | Default | Description |
|---|---|---|
| `github_token` | `${{ github.token }}` | Token used for comments, labels, statuses and artifacts. |
| `config_path` | `.github/mu.yml` | Path of the configuration file. |
| `allow_commands` | `plan,apply,unlock` | Comma-separated comment commands that may run: `plan`, `apply`, `unlock`, `import`, `state`. `help` is always allowed. |
| `default_terraform_version` | `latest` | Terraform version for projects without `terraform.version`: an exact version, or `latest`. |
| `disable_summary_log` | `false` | Do not write Terraform output to the job summary. |
| `emoji_reaction` | `+1` | Reaction added to comments that mu picks up: `+1`, `-1`, `laugh`, `confused`, `heart`, `hooray`, `rocket` or `eyes`. |
| `provider_plugin_cache` | `false` | Cache Terraform provider plugins between runs with `actions/cache`. |
| `plan_retention_days` | `7` | Days to keep plan files in the Actions artifacts. A plan that expires before `mu apply` has to be planned again. Empty or `0` keeps them for the repository's artifact retention period. |

mu only minimizes its own earlier comments when it posts as `github-actions`, that is, with the default `github_token`.

### Outputs

| Output | Description |
|---|---|
| `projects` | JSON array of the projects planned or applied by this run. |

```json
[
  {
    "name": "production",
    "dir": "terraform/production",
    "workspace": "default",
    "mode": "plan",
    "result": "Plan: 1 to add, 0 to change, 0 to destroy.",
    "action_url": "https://github.com/OWNER/REPO/actions/runs/123456789"
  }
]
```

`mode` is `plan` or `apply`. Read it in a later step with `fromJSON(steps.mu.outputs.projects)`.

## Encrypting plan files

Plan files can contain secrets, and anyone with read access to the repository can download its Actions artifacts. Set the `MU_PLAN_ENCRYPTION_KEY` environment variable to have mu encrypt plan files with that key before they are uploaded.

1. Generate a random key and save it as an Actions secret, for example `MU_PLAN_ENCRYPTION_KEY`:

   ```sh
   openssl rand -base64 32
   ```

2. Pass the secret to the mu step as an environment variable. The `env:` of the job works too.

   ```yaml
   - name: "mu"
     id: mu
     uses: yu-icchi/mu@v0
     with:
       config_path: .github/mu.yaml
     env:
       MU_PLAN_ENCRYPTION_KEY: ${{ secrets.MU_PLAN_ENCRYPTION_KEY }}
   ```

The run log shows `plan file encryption: enabled` when mu picked up the key.

How it works:

- After `terraform plan`, mu encrypts the plan file into `<project>_<workspace>_<number>.tfplan.age`, deletes the plain plan file, and uploads only the encrypted one. The artifact name is the same as without encryption. The artifact also has a file `<project>_<workspace>_<number>.tfplan.json`, which is not encrypted. It has nothing but the commit of the base branch that was planned.
- `mu apply` decrypts the downloaded file, applies it, and then deletes both the encrypted and the decrypted file.
- The encryption is authenticated. A plan file encrypted with another key, or changed after `mu plan`, is not applied. While the key is set, `mu apply` also refuses plan files that are not encrypted, so the plan that is applied is always one that mu encrypted with this key.
- mu removes `MU_PLAN_ENCRYPTION_KEY` from its environment when it starts, so Terraform, providers and the pull request's code do not inherit it. For the same reason, the [configuration file](#environment-variables) cannot reference it.
- Files are in the [age](https://age-encryption.org) format, with the key as the passphrase (scrypt and ChaCha20-Poly1305). Deriving the key with scrypt takes about a second each time a plan file is encrypted or decrypted.

To read an encrypted plan yourself, download and unzip the artifact, then run `age --decrypt -o plan.tfplan <file>.tfplan.age` and enter the key as the passphrase. `terraform show plan.tfplan` in the initialized project directory prints the plan.

When you set, change or remove the key, plan files made before cannot be applied: `mu apply` explains why and asks you to run `mu plan` again. Use the same key in every workflow that runs mu for the repository, since a plan made by one run is applied by another.

## Masking sensitive values

Terraform shows values marked as sensitive as `(sensitive value)`: variables and outputs with `sensitive = true`, values wrapped in `sensitive()`, and attributes that providers mark as sensitive. Mark secrets as sensitive first. It is the only way to hide values that exist only inside Terraform, such as generated passwords or values read from a secret store.

As a safety net, set `MU_MASKS` to have mu replace known values with `***` in everything Terraform outputs through it: pull request comments, the job summary, the job log, the `projects` output and error messages. GitHub masks secrets in the job log, but not in the comments mu posts.

```yaml
- name: "mu"
  id: mu
  uses: yu-icchi/mu@v0
  with:
    config_path: .github/mu.yaml
  env:
    TF_VAR_db_password: ${{ secrets.DB_PASSWORD }}
    MU_MASKS: env:TF_VAR_db_password,regexp:AKIA[0-9A-Z]{16}
```

| Mask | Replaces |
|---|---|
| `env:NAME` | The value of the environment variable `NAME` of the mu step. An empty or unset variable masks nothing. |
| `regexp:EXPR` | What the regular expression `EXPR` matches, in [RE2 syntax](https://github.com/google/re2/wiki/Syntax). An expression that matches the empty string is rejected. |

- Separate masks with `,`. For expressions that contain `,`, set `MU_MASKS_SEPARATOR` to another separator, such as `;`.
- Whitespace around each mask is ignored, so the list can span several lines.
- The format is the same as `TFCMT_MASKS` of [tfcmt](https://github.com/suzuki-shunsuke/tfcmt).
- The run log shows how many values and expressions are masked (`masks: 1 values, 1 regular expressions`), and names `env:` variables that are empty or not set.

Limits:

- Only the text as given is masked. A value that Terraform prints in another form, for example base64-encoded or escaped in JSON, is not. Mark such values as sensitive, or add a mask for that form.
- The job log is masked line by line, so a value that spans lines may not be masked there.
- Plan files keep all values. [Encrypt them](#encrypting-plan-files) to protect the artifacts.

## Security

- **Who can run commands.** `issue_comment` workflows run with your repository's secrets and a write token, and mu runs Terraform on the pull request's code. Terraform can run arbitrary code during `plan` (providers, external data sources), so anyone who can trigger mu can use your credentials. mu therefore runs comment commands only for people with write access. Keep the `author_association` condition of the [workflow](#workflow) above too, especially in public repositories: the steps before mu, such as those that set up credentials, run before mu can check the access. The condition alone is not enough, since members and collaborators may have read access only. Read pull requests from forks before commenting `mu plan` on them.
- **Terraform output can contain secrets.** Plan and apply output goes to pull request comments, the job summary and the job log, which everyone with read access to the repository can see. Mark secrets as sensitive in Terraform, and [mask](#masking-sensitive-values) known values as a safety net.
- **Plan files contain sensitive values.** Plan files can include secrets in plain text, and Actions artifacts can be downloaded by anyone with read access to the repository. Set `MU_PLAN_ENCRYPTION_KEY` to [encrypt them](#encrypting-plan-files). mu deletes a plan file when it is applied, when `mu unlock` runs and when the pull request is closed. Until then, the plan files of earlier commits are kept too, although `mu apply` does not use them. Other plan files expire after `plan_retention_days` (7 by default).
- **Only plan files from your own repository are applied.** Workflow runs for pull requests from forks run the fork's workflow files and can upload artifacts into your repository under any name, including the name of another pull request's plan file. `mu apply` ignores artifacts uploaded by runs whose head repository is not your repository. If a private repository sends write tokens to workflows from forks, plan pull requests from forks with the `mu plan` comment before `mu apply`. People with write access can still upload artifacts from their branches; [encrypting plan files](#encrypting-plan-files) also rejects plan files that were not made with your key.
- **Approvals.** Anyone can approve a pull request in a public repository, so `apply.require_approvals` counts only reviewers with write access. An approval also stops counting when new commits are pushed, so that every applied change has been seen. The number of approvals comes from the [default branch](#apply-conditions), so that a pull request cannot lower it, whatever branch it is opened into. Protect the default branch, since whoever can push to it can change the conditions.
- **The GitHub token stays with mu.** mu removes `github_token` and `MU_PLAN_ENCRYPTION_KEY` from its environment when it starts, so Terraform and the pull request's code do not inherit them. Other secrets you pass to the step, such as cloud credentials, are still visible to them.
- **The mu binary is pinned by checksum.** The action downloads mu from this repository's releases and checks its SHA-256 against the value in `action.yaml`, so a release asset replaced after the release is not run.
- **Pin the action.** Use a tag such as `v0.0.14` or a commit SHA when you need to control upgrades.

## Limitations

- Runs only on Linux x86_64 runners. The action downloads the `x86_64` build of mu and needs `bash`, `curl` and `tar`. Self-hosted runners need version 2.327.1 or later, since the GitHub actions that mu uses run on Node.js 24.
- Handles only the `pull_request` and `issue_comment` events. `pull_request_target` is not supported.
- Merge queues do not work with a required `mu/apply` status, since mu does not run for the commits of the queue.
- GitHub does not say why it blocks a merge, so mu checks the usual reasons: reviews, conversations and required checks. When a required `mu/apply` status blocks the merge, `mu apply` does not notice other reasons, such as unsigned commits or required deployments. GitHub still enforces them at the merge.

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| Nothing happens after a comment | The comment must start with `mu <command>` and be a single line. A command not in `allow_commands` gets an "unknown command" reply. With the [workflow](#workflow) above, comments from users who are not owners, members or collaborators are ignored. |
| `mu ... was not run, because ... does not have write access to this repository` | Only people with [write access](#commands) can run commands. Ask someone who has it to comment, or have the write, maintain or admin role granted. Bots of GitHub Apps cannot run commands. |
| `mu ... was not run, because the pull request cannot be merged` | The command needs a pull request that GitHub allows to merge (see [Commands](#commands)). The comment lists the reasons: resolve conflicts, update the branch, mark a draft ready for review, or get the required reviews and checks. If GitHub is still checking, retry a moment later. To run `mu apply` for a project without this condition, set [`require_mergeable: false`](#apply-conditions). |
| `GitHub blocks it for a reason that mu cannot see` | The reviews, conversations and required checks that mu can see are fine, but GitHub still blocks the merge. Look at the merge box of the pull request, for example for unsigned commits or required deployments. A rule about who can push to the branch can be the reason too, if it does not include the token of mu. If the reason is fine for you, set [`require_mergeable: false`](#apply-conditions). |
| The job fails with `find out why merging the pull request is blocked: ...` | mu could not read the reviews, checks or rules of the pull request. Give the job the permission `checks: read`, as in the [workflow](#workflow) above. |
| The status `mu/apply` stays pending | A project is not applied. The statuses `mu/apply: <project>` show which one, unless it was not planned yet. Run `mu plan` and `mu apply`. If the pull request will not be applied, close it. |
| `This project is currently locked by PR: #N` | Another pull request holds the [project lock](#project-lock). Finish or close it, run `mu unlock` there, or delete the `mu_lock_<project>` label. |
| `The operation was canceled because #N is currently in progress` | Another mu command is running on this pull request. If none is running, delete the `mu_in_progress_<number>` label or comment `mu unlock`. |
| `Nothing was planned, because the code that is checked out (...) is not that of the latest commit` | New commits were pushed after the `mu plan` comment. Run `mu plan` again. If it happens every time, the workflow checks out something else than `refs/pull/<number>/merge` for comments, or commits on top of it (see [Workflow](#workflow)). |
| `There is no saved plan of the latest commit` | New commits were pushed after the plan, the plan failed, or it was already applied, removed by `mu unlock` or `mu import`, or has expired. Plans saved by mu v0.0.12 or earlier are not found either. Run `mu plan`. |
| `The saved plan of the ... project was not applied, because ...` | The base branch changed the project after the plan, so the plan is outdated (see [Apply conditions](#apply-conditions)). Do what the comment asks for: run `mu plan` again, or bring the changes of the base branch into the pull request. If the comment says that the plan `does not tell which commit` it was made with, an earlier version of mu made it, so run `mu plan` once. To apply such plans anyway, set `require_undiverged: false`. |
| `The plan file for the ... project is encrypted, but MU_PLAN_ENCRYPTION_KEY is not set` | The plan was made with [encryption](#encrypting-plan-files), but the run that applies it has no key, for example because the secret is not passed to this workflow or the key was removed. Pass the key, or run `mu plan` again. |
| `The plan file for the ... project is not encrypted, but MU_PLAN_ENCRYPTION_KEY is set` | The plan was made before the key was set. Run `mu plan` again. |
| `Could not decrypt the plan file for the ... project` | The plan was encrypted with another key, for example before the key was changed, or the artifact was changed after `mu plan`. Run `mu plan` again. |
| `There is no project to run mu plan on.`, `There is no project to plan.` or `The specified project could not be found.` | No project matches the changed files, no target is in the workspace given with `-w`, or the pull request does not change the project named with `-p` (no changed file matches its `plan.paths` or is under its `dir`). |
| `Please limit to one target project.` | `mu import` and `mu state rm` work on one project at a time. Add `-p PROJECT`. |
| `At least N approvals are required before running mu apply.` | The project has `apply.require_approvals`. Only approvals of the latest commit by people with write access count, so approvals from before the last push need to be given again. Get the approving reviews and comment `mu apply` again. If the number is not the one in your pull request, see [Apply conditions](#apply-conditions). |
| `Nothing was applied, because ... does not exist on the default branch` | `mu apply` reads the [apply conditions](#apply-conditions) from the configuration file on the default branch, which has no file at `config_path`. Merge the configuration file there first. A file that the workflow generates is not enough. |
| `the config file is outside the repository` | `config_path` points outside the repository, so `mu apply` cannot read the file from the default branch. Move the configuration file into the repository. |
| `invalid config` | The [configuration file](#reference) has a mistake, which the message names: a missing or unknown key, a project name used twice, an invalid pattern in `plan.paths`, or a Terraform version that is neither exact, such as `1.9.8`, nor `latest`. If the message says `on the default branch`, the mistake is in the file there, so fix it on that branch. |
| `terraform version mismatch` | The binary at `terraform.exec_path` is not the version in `terraform.version`. |
| `Error acquiring the state lock` in the plan or apply output | A Terraform state lock is left from an interrupted run. Release it with `mu unlock -p PROJECT --force-unlock LOCK_ID`. |

## Development

Requirements: Go (the version in `go.mod`), Docker for the tests in `pkg/terraform` (they start LocalStack with testcontainers), and [golangci-lint](https://golangci-lint.run/) v2.

```sh
make test                                  # go test -race ./...
make lint                                  # golangci-lint run
make build-linux-x86_64 VERSION=v0.0.0-dev # ./bin/mu_Linux_x86_64.tar.gz
```

### Releasing

1. **Actions → release mu application → Run workflow** on `main` with the new version, e.g. `v0.0.14`. This creates the `mu/v0.0.14` tag and a release with the Linux binaries. Turn on `dry_run` to only build.
2. The workflow opens the pull request `chore: Update mu version to v0.0.14`, which points `action.yaml` at the new release and its SHA-256 checksum. The workflow checks that the published asset matches the build before it opens the pull request. Merge it.
3. Tag the merge commit with the action version and push the tag:

   ```sh
   git tag v0.0.14 <merge commit> && git push origin v0.0.14
   ```

   The **Update Major Version** workflow then moves the `v0` tag, so users of `yu-icchi/mu@v0` get the new release.

## License

[MIT](LICENSE)
