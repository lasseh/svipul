## Agent skills

### Issue tracker

Issues are local markdown files under `.scratch/<feature>/`. See `docs/agents/issue-tracker.md`.

### Triage labels

The five default triage labels, recorded as a `Status:` line in each issue file. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: one `GLOSSARY.md` and `docs/adr/` at the repo root. See `docs/agents/domain.md`.

### Review

Review every branch with `/mattpocock-skills:code-review` against `main` before reporting it done, docs and test write-ups included. The standards are the rules in `docs/adr/0001-design-rules.md`.

## Commit messages

Write commit messages the way kly (the upstream author) wrote the first 73. This replaces the message format of the global Git Conventions and the `fix: ...` example in `/commit`: no `type:` prefix, no lowercase subject. The rest of Git Conventions still applies (branch naming, explicit staging, one logical change per commit). The December 2026 `type: subject` commits are the dropped format; keep their habit of citing ADR rule codes, e.g. `(ADR-0001 G11)`, where a change implements one.

- **Subject:** capitalized imperative, short (most under 50 characters), no trailing period: `Add toml config support`, `Redact broker password in log`, `Make broker URL configurable (finally)`. A scope prefix only when it names a binary or directory: `Addjob: Use flags instead of hard-coded os.Args[1]`, `orders: Just poll the e* interfaces, not loopback on the vm`.
- **Subject only** for small, self-explaining changes: `Bump modules`, `Format fixes`, `Update README`, `Add missing copyright headers`.
- **Body** when the why is not obvious: plain conversational prose, first person (`we`, `I`) is fine, wrapped at 72. Lead with the problem or the reason, then the change. Say plainly what is still rough or left for later.
- A side change goes in a closing `Also ...` paragraph. When a commit unavoidably carries several significant changes, list them numbered.

```
Add tolerance for NoSuchObject to Get

If doing a GetElements, we don't want the entire thing to stop because
one interface is acting strange.
```

```
Rename everything to svipul

Also: The worker is now just known as cmd/worker, since that's what it
is. The project is bigger than a single worker.
```
