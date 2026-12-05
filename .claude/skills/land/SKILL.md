---
name: land
description: Ship the current feature branch end to end without opening GitHub — commit pending work, pass make check, push, open the PR, wait for CI and fix failures, squash-merge, delete the branch, and sync master.
disable-model-invocation: true
---

# Land the current feature branch

Running `/land` authorizes every step below, including commits, the push, and the squash merge. Don't stop to ask unless a step says so.

## 1. Preconditions

- The current branch must be a `feature/` branch. If it's `master`, stop: there's nothing to land.
- If there are uncommitted changes, commit them on this branch with a message that summarizes them, ending with the attribution line from the session's commit instructions.

## 2. Local gate

Run `make check`. If it fails, fix the cause, run it again, and commit the fix. Stop and report if it still fails after three attempts.

## 3. Push and open the pull request

```bash
git push -u origin HEAD
gh pr view --json number,url,state 2>/dev/null || gh pr create --base master --title "<title>" --body "<body>"
```

- **Title:** what the branch does, in the imperative and under 70 characters. It becomes the squash commit's subject.
- **Body:** a short summary and a bullet list of changes, taken from the branch's commits (`git log master..HEAD`). End it with the attribution line from the session's PR instructions. It becomes the squash commit's message.
- If a PR already exists and is open, reuse it. If it was closed or merged, stop and report.

## 4. Wait for CI

```bash
gh pr checks <number> --watch --fail-fast
```

If it reports that no checks exist yet, the run hasn't started: wait about 15 seconds and retry, up to 5 times. Use the Monitor tool with an until-loop if a foreground `sleep` isn't allowed.

If a check fails:

1. Read the failure: `gh run view <run-id> --log-failed`.
2. Fix it on this branch. A failure in `plugin-build` is a toolchain or code problem: see the core document's pinning gotcha.
3. Run `make check`, then commit and push.
4. Watch again. Stop and report after three failed rounds.

## 5. Merge and clean up

```bash
gh pr merge <number> --squash --delete-branch
git switch master
git pull --ff-only
```

Confirm the PR shows as merged with `gh pr view <number> --json state` (expect `MERGED`). If the local feature branch still exists, delete it with `git branch -D <branch>`. Squash merges need `-D`, because Git doesn't see the branch's commits on `master`.

## 6. Report

Give the PR URL, the squash commit on `master` (`git log -1 --oneline`), the CI result, and any fixes made along the way.
