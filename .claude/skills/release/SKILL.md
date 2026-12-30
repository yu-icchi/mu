---
name: release
description: Release a new version of mu and move the v0 tag
argument-hint: vX.Y.Z
disable-model-invocation: true
---

Release mu $ARGUMENTS. Every workflow that uses `yu-icchi/mu@v0` gets it, so stop and report when a step does not give the expected result. Follow "Releasing" in README.md, with these checks:

1. Before: the version is new and follows the latest tag, `main` is up to date, and CI passed on its latest commit. List the changes since the last release, and name those that need action from users.
2. Run the release workflow with `dry_run`, then without it on the same commit.
3. Download the published `mu_Linux_x86_64.tar.gz`. Its SHA-256 must be the one in the pull request that the workflow opened, and the binary must print the new version.
4. CI does not start on that pull request. Push a commit to its branch that updates the version in README.md. Keep mentions of older versions that describe their behavior. Wait for CI.
5. Ask before merging, then squash-merge. Tag the merge commit and push the tag.
6. After: `v0` and the new tag point at the merge commit, and the install step of `action.yaml` at `v0` works in a linux/amd64 container.
