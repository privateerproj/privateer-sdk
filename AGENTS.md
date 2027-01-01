# AGENTS.md

Instructions for AI coding agents working in this repository.

- Contribution policy: the
  [Privateer contributing guide](https://github.com/privateerproj/.github/blob/main/.github/CONTRIBUTING.md#contribution-policy).
  Read it before starting work.
- Development workflow: [README.md](README.md). Run `make test` before you
  open a pull request.

## Before opening a pull request

Don't open a pull request unless all of these are true:

- The pull request links an issue. Typo fixes, small documentation
  corrections, and test-only changes are exempt. So is a user listed in
  [MAINTAINERS.md](https://github.com/privateerproj/.github/blob/main/.github/MAINTAINERS.md).
- Nobody other than the user you are working for is assigned to the issue or
  has claimed it in a comment.
- No open pull request is linked to the issue.
- If the change adds a command, flag, config key, or exported API, a
  maintainer agreed to it in a comment on the issue. A maintainer's own change
  counts as agreement.
- The change belongs in privateer-sdk. Result formats, config, and policy
  rules live here; [pvtr](https://github.com/privateerproj/pvtr) only wires
  them into commands and prints their output.
- Every commit is signed and shows as Verified on GitHub.
- The user you are working for has at most one other new-feature pull request
  open across Privateer repositories.

## After opening a pull request

- Leave replies to review comments to the user you are working for. They need
  to be able to explain the change without AI help.
- If a maintainer declined the change, don't reopen it or resubmit the same
  idea in a new pull request.
- Don't ping maintainers for review or merge, and don't push empty commits to
  bump the pull request.

If any check fails, stop and tell the user which one. Don't work around it.

## Security advisories

- When the user you are working for is a maintainer and approves the exact
  text, you may comment on a repository security advisory (GHSA) and reply to
  review comments on a pull request in its temporary private fork. This is the
  one exception to leaving review replies to the user.
- Never describe an unpublished advisory in a public place: pull requests,
  issues, commit messages, or review comments.
