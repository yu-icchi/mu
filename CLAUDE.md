# mu

Terraform pull request automation that runs as a composite GitHub Action (`action.yaml`) and a Go binary. State lives in GitHub: artifacts (plans), labels (locks), comments and commit statuses. README.md is the user documentation.

## Commands

- Fast tests (about 10 s, no Docker): `go test -race $(go list ./... | grep -v pkg/terraform$)`
- All tests: `make test`. `pkg/terraform` needs Docker (LocalStack) and downloads Terraform.
- Lint: `make lint`. It skips `_test.go` files, so run gofmt on those yourself.
- Mocks: never edit `mock/mock.go`. After changing an interface, run `go generate ./...`.

## Things that are easy to break

- `action.yaml` installs a released binary, pinned by `VERSION` and `SHA256`. A change in Go code reaches users only with the next release. Never edit these two values by hand; the release workflow does.
- Plans are applied by name. The artifact name must contain the head SHA (`genArtifactName`), so that `mu apply` never finds a plan of an earlier commit. The SHA must be that of the code that was planned.
- Terraform runs code of the pull request as a child process. Read tokens and keys with `action.TakeInput` or unset them, and never log them.
- Select the workspace after `terraform init`, never before.
- `mu.yaml` is decoded strictly. A new key needs a field in `pkg/config`, a case in `Validate` if it can be wrong, and a row in the README.
- Workflow runs of forks can upload artifacts under any name, and anyone can approve a pull request. Keep the checks that a plan was uploaded by this repository and that approvals come from people with write access.

## Conventions

- Write code, comments, commits, pull requests and the README in English. `docs/README.ja.md` is its Japanese translation: change both in the same pull request.
- Commit and pull request titles: `fix: …`, `feat: …`, `docs: …` or `chore: …`, then a capitalized imperative sentence. Pull requests are squash-merged.
- Work on a branch. `main` accepts direct pushes, so nothing stops you from pushing there by mistake.
- When behavior or a message changes, update the README in the same pull request, including the Troubleshooting table, which quotes messages.
- A bug fix comes with a test that fails without the fix.
- Pin actions in workflows to a commit SHA with the version in a comment.
