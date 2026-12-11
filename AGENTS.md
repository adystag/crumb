## Agent skills

### Issue tracker

Issues live in GitHub Issues (`adystag/crumb`) via the `gh` CLI. See `docs/agents/issue-tracker.md`.

### Triage labels

Default triage role labels (`needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`). See `docs/agents/triage-labels.md`.

### Domain docs

Single-context repo (`GLOSSARY.md` and `docs/adr/` at the repo root). See `docs/agents/domain.md`.

## Git

- Use Conventional Commits with simple, descriptive messages.
- Rebase feature and ticket branches onto the target branch before opening a PR or squash-merging back:
  - Local repo: `git rebase <target>`
  - Remote configured: `git pull --rebase origin <target>`
- Always squash-merge.
