# kei-kun

A self-hosted Discord moderation bot: anti-spam and event logging for one server per deployment,
in Go with Postgres, as one container.

## Features

- **Anti-spam** ([docs](docs/antispam.md)): a honeypot channel that bans or softbans whoever posts
  in it, and cross-channel duplicate detection that times the author out and deletes the copies.
  Every action is recorded as a case and alerted in the mod log.
- **Cases** ([docs](docs/cases.md)): every action is a case, numbered per server and posted to the
  mod log in one message with its alert; a reason edit edits that post. `/case` shows one case and
  `/history` a member's cases, for staff only.
- **Warnings and notes** ([docs](docs/cases.md#commands)): `/warn` opens a warning and DMs the
  member, recording whether the DM got through; `/note` records a note; `/reason` edits a case's
  reason. For staff only.
- **Member actions** ([docs](docs/commands.md)): `/timeout`, `/untimeout`, `/kick`, `/ban` (members
  and users not in the server), `/softban` and `/unban`, each recorded as a case with the reason in
  Discord's audit log; timeouts, kicks and bans DM the member. Staff, the owner and members at or
  above the bot's or the moderator's highest role are refused. For staff only.
- **Shadow mode** ([docs](docs/antispam.md#shadow-mode)): anti-spam detects and alerts without
  acting. On by default.
- **Event logging** ([docs](docs/logging.md)): message edits, deletes and bulk deletes; joins and
  leaves; nickname, role and server avatar changes; bans, unbans, kicks and timeouts with moderator
  and reason from the audit log.
- **Settings in the database** ([docs](docs/configuration.md)): seeded from the environment on the
  first start, versioned with an audit trail, edited with the admin CLI (`kei-kun settings`).
- **`/status`** ([docs](docs/operations.md#status)): uptime, gateway latency and the
  health of each module, for staff only.

## Quick start

Requires Docker with Compose and a Discord application with a bot token ([setup](docs/setup.md)).

```sh
cp .env.example .env    # set DISCORD_TOKEN, GUILD_ID, POSTGRES_PASSWORD and the channel IDs
docker compose up -d --build
docker compose logs -f kei-kun
```

Anti-spam starts in shadow mode. Intents, permissions, seeding and going live:
[docs/setup.md](docs/setup.md).

## Documentation

- [Setup](docs/setup.md): Discord application, permissions, configuration, first start, going live
- [Operations](docs/operations.md): running, health, shutdown, backups, Postgres upgrades
- [Configuration](docs/configuration.md): environment variables, settings, settings CLI
- [Commands](docs/commands.md), [cases](docs/cases.md), [anti-spam](docs/antispam.md) and
  [logging](docs/logging.md)
- [Architecture](docs/architecture.md), [development](docs/development.md),
  [code standard](docs/code-standard.md), [decision records](docs/adr/README.md)

## Development

```sh
make hooks     # once per clone: pre-commit format and lint
make generate  # after editing a queries.sql or a migration
make lint      # format check, go vet, golangci-lint
make test-db   # all tests against a throwaway Postgres container
make docker    # production image
```

Details: [docs/development.md](docs/development.md).
