# Workflow

Repo: the `origin` Gitea remote, `nironwolf/frankenmux` (CLI: `tea`, already logged in).

## Issue lifecycle

1. **Draft.** An agent or the owner opens an issue from a template in
   `.gitea/ISSUE_TEMPLATE/`, labeled `status/triage`. Exploring in order to *write* the
   issue is fine. Implementing is not.
2. **Ready.** The owner applies `status/ready` (or approves in a comment).
3. **Branch** `<issue#>-<short-slug>` (e.g. `14-libmpv-render-context`) from `main`.
   Parallel agents each work in their own worktree.
4. **PR** with a body that says `Closes #N`. Fill in the template, including the
   Evidence table. Apply a `risk:` label.
5. **CI** must pass.
6. **Review** according to the risk tier below. Findings go in PR comments.
7. **Squash-merge** by the orchestrator. The owner can veto at any point.

Issues hold the discussion. When an issue reaches a conclusion, edit the issue body to
state it, so nobody has to read the whole thread.

## Labels

| Group | Labels |
| --- | --- |
| type | `feature`, `bug`, `spike` (time-boxed; produces findings, not product code), `adr`, `chore` |
| status | `triage`, `ready`, `blocked`, `needs-owner` |
| risk | `low`, `high` |
| area | `render`, `color`, `media`, `inventory`, `merge`, `ui`, `settings`, `integrations`, `build`, `docs` |
| other | `needs/windows-validation`, `agent/codex` (scoped tightly enough to delegate) |

Labels are scoped (`scope/name`). `type/`, `status/` and `risk/` are **exclusive**: an
issue can have only one label from each of those scopes, so applying `status/ready`
removes `status/triage` automatically. `area/` labels can be combined.
`scripts/gitea-labels.sh` creates the labels and is safe to re-run.

## Review tiers

- `risk/low` (docs, tests, small refactors, UI polish): self-check plus CI.
- `risk/high` (rendering, color, sync/alignment, merge/staging/verification, schema and
  migrations, source immutability, cgo/native code, path handling, secrets): a
  cross-family review is required. Each blocking finding must be fixed or rebutted in
  the PR.
- `adr`: a cross-family review and a contrarian review, then owner acceptance.

## Decision records (ADRs)

Write an ADR only for choices that are hard to reverse: GUI/rendering stack, persistence
and schema format, merge verification method, color pipeline, license, and distribution.
Keep each to about one page and use `docs/decisions/0000-template.md`. Status moves
from `Proposed` to `Accepted` only by the owner. Add new ADRs to
`docs/decisions/README.md`. Smaller decisions are recorded in the issue or PR that made
them. **There is no living spec document.** To change requirements, open an issue that
amends `docs/brief/`.

## Git style

- **Trunk-based.** `main` is the only long-lived branch and is protected in Gitea: changes
  land by PR only, and CI must pass. There is no dev branch.
- **Squash merges.** One commit per issue on `main`. Branch commits can be free-form.
- **Conventional Commits PR titles**, which become the squash commit: `type(scope): summary`.
  - Types: `feat`, `fix`, `perf`, `refactor`, `test`, `docs`, `build`, `ci`, `chore`.
  - Scopes follow the `area/` labels, plus `ci` (workflows) and `deps` (dependency
    bumps): `feat(render): libmpv GL render context`, `ci(ci): cache Go modules`.
    The scope is optional.
  - Gitea appends the PR number on squash. CI lints the title.
  - Breaking changes use `!` (`feat(schema)!: ...`). Before 1.0 they bump the minor version.
- **Releases** are annotated SemVer tags on `main`:
  - `v0.1.0` is the first usable comparator. Pre-releases are `vX.Y.Z-rc.N`.
  - Pushing a tag makes CI build the Linux and Windows artifacts and publish a Gitea Release.
  - The changelog is generated from commits (git-cliff).
  - The version is injected at build time (`-ldflags -X`), never hard-coded.
  - Create a `release/vX.Y` branch only if an old release needs a patch.
  - Only the owner creates release tags, or explicitly authorizes them.
- **Milestones** in Gitea group issues. A milestone does not have to match a release.
- Never force-push `main`. Rewriting your own unmerged branch is fine.

## `tea` commands

```sh
tea issues ls --repo nironwolf/frankenmux --state open
tea issues create --repo nironwolf/frankenmux --title "..." --labels type/feature,status/triage --body-file FILE
tea pulls create --repo nironwolf/frankenmux --head BRANCH --base main --title "feat(x): ..." --description "Closes #N ..."
tea comment --repo nironwolf/frankenmux N "review findings..."
```
