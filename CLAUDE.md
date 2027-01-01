# kei-kun

A general-purpose, self-hosted Discord bot (moderation, logging, anti-spam), one server per
deployment (the stored binding, ADR 0012). Go + disgo, Postgres (pgx, goose), one binary in Docker. Overview and quick
start: `README.md`; everything else is in `docs/`: setup, operations, architecture, development,
configuration, code standard, one page per feature, ADRs.

## Before any feature or fix

- Do the architecture check first: `docs/development.md#architecture-check`. If an architecture change would make it cleaner,
  stop: propose it as an ADR and wait for the decision. Don't work around it and don't make it yourself.
- State the result in the branch description: `Architecture check: fits as-is` or `needs ADR NNNN`.
- How a module is built today, job by job, with the code to copy from: `docs/development.md#how-a-module-is-built`.

## Scope and done

One narrow slice per branch. Done means: unit tests for the logic, integration tests against Postgres
for anything touching the DB (`internal/testdb`), `docs/<feature>.md` and `docs/configuration.md` /
`.env.example` updated, `make fmt lint test-db` clean, CI green.

## Generic by design

The bot is for any server that self-hosts it. No server-specific names, IDs, channel or role
wording, or assumptions in code, comments, user-facing text, tests or public docs: everything about
a server is configuration (settings or environment). User-facing text (replies, alerts, audit-log
reasons, setting labels and help) is neutral and professional.

## Wording

All user-facing text (bot replies, embeds, errors, operator log messages, CLI output, the
dashboard) uses terse, direct language: name the thing and its state. No conversational phrasing,
no explainer sentences, no instructions where a state will do. Log attribute keys don't change for
wording. Docs stay plain and neutral: they describe the bot, not the reader's to-do list.

- Replies to members are sentences and end with a period: `Not staff.`, `Expired.`
- Titles, labels, fields and CLI lines don't: `Honeypot: banned`, `antispam saved: revision 8`.
- CLI errors and log messages are lowercase: `conflict: antispam is now revision 8; nothing written`,
  `settings: stored group invalid, modules down`.
- Status lines are `Label: value`: `Issue hints: Shadow`, `Messages kept: ~12`.

**Exception: what members read while filing an issue** (`/issue new`, `/issue mine` and the messages about what became of it). It is for somebody
who reads nothing and doesn't know GitHub: whole friendly sentences in everyday words that say what to press next, and first of all whether the
report is sent. No *draft*, *duplicate*, *repository* or *preview*. The dashboard, staff's posts and logs about it stay terse.

User-facing text other than logs, CLI output and docs is a catalog message, never a literal in code
(ADR 0007; `docs/development.md#messages`, `make i18n-check`).

## Code standard

`docs/code-standard.md` is binding; `make lint` enforces its mechanical part. The key rules:

- No globals or package-level mutable state; no `init`.
- Constructor injection: dependencies come in through `New(...)`.
- Interfaces are declared by the consumer, with only the methods it uses.
- Logging is `log/slog` through the injected logger, static messages, snake_case attributes; never `fmt.Print`/`log`.
- Errors are wrapped with `%w` and context, never swallowed; no `(nil, nil)`.
- `ctx` is the first parameter of anything doing I/O; no `context.Background()` below entry points.
- Every goroutine has an owner and a way to stop.
- A `//nolint` names one linter and gives a reason; fix findings rather than silence them.

## Commands

```sh
make fmt         # gofumpt + gci
make generate    # query code (sqlc), API types (tygo), message accessors (cmd/i18ngen)
make i18n-check  # message catalogs: English metadata, translations, limits, unused messages
make lint        # format check, go vet, golangci-lint (pinned), cmd/handlercheck
make test        # unit tests, -race (DB tests skip)
make test-db     # all tests against a throwaway Postgres container (compose's version)
make docker      # production image
make hooks       # once per clone: pre-commit format + lint (+ generated-code and message checks, + web/)
make web-lint web-test web-build  # dashboard front end (Node + pnpm, docs/development.md#web-front-end)
```

## Private docs

`private-docs/` is a submodule pointing at a private, access-restricted repository with operational
notes. If you have access, run `git submodule update --init --checkout private-docs` and read
`private-docs/CLAUDE.md` before working; its rules apply on top of this file. Nothing from it is copied
into this repository. It's not needed to build, test or contribute, and recursive clones skip it
(`update = none`).

## Containers

Clean up after yourself: `make test-db` starts its own Postgres container and removes it, and anything
else you start for testing is removed when you're done. Leave containers, images and volumes you
didn't create alone.

## Git

- Commits as in `docs/code-standard.md#commits`: signed, authored as the maintainer, one-line imperative subject, no issue
  numbers, no AI attribution or co-author trailers, one or two per slice.
- Push the branch; don't merge to `main` or open PRs unless asked.
