# kei-kun

A self-hosted Discord moderation bot: anti-spam and event logging for one server per deployment,
in Go with Postgres, as one container.

## Features

- **Anti-spam** ([docs](docs/antispam.md)): a honeypot channel that bans or softbans whoever posts
  in it, and duplicate message detection that times the author out and deletes the copies.
  Every action is recorded as a case and alerted in the mod log.
- **Cases** ([docs](docs/cases.md)): every action is a case, numbered per server and posted to the
  mod log in one message with its alert; a reason edit edits that post. `/case` shows one case and
  `/history` a member's cases, for staff only.
- **Warnings and notes** ([docs](docs/cases.md#commands)): `/warn` opens a warning and DMs the
  member, recording whether the DM got through; `/note` records a note; `/reason` edits a case's
  reason. For staff only.
- **Cases from Discord** ([docs](docs/cases.md#cases-and-the-audit-log)): bans, unbans, kicks and timeouts done in
  Discord or by another bot open cases too, also those from while the bot was down.
- **Member actions** ([docs](docs/commands.md)): `/timeout`, `/untimeout`, `/kick`, `/ban` (members
  and users not in the server), `/tempban` (the bot lifts it at its end), `/softban` and `/unban`, each recorded as a case with the reason in
  Discord's audit log; timeouts, kicks and bans DM the member. Staff, the owner and members at or
  above the bot's or the moderator's highest role are refused. For staff only.
- **Saved commands** ([docs](docs/commands.md#saved-commands)): `!name @member` warns, times out or kicks a member with a saved
  reason, for the roles picked for it.
- **Saved reasons** ([docs](docs/commands.md#saved-reasons)): suggested by name at the reason of a command and in the
  dashboard's dialogs.
- **Channel actions** ([docs](docs/channels.md)): `/purge` deletes a channel's messages by count,
  member, kind or text, over 50 only after a preview; `/slowmode`; `/lock`, for a time or until
  `/unlock`, which puts the channel's permissions back as they were; `/lockdown`, which does that to
  every open channel at once. All also on the dashboard, with
  their history. For staff only.
- **Shadow mode** ([docs](docs/architecture.md#module-modes)): a feature runs without acting, and the
  [shadow log](docs/shadowlog.md) shows what it would have done.
- **Event logging** ([docs](docs/logging.md)): message edits, deletes and bulk deletes; joins and
  leaves; nickname, role and server avatar changes; bans, unbans, kicks and timeouts with moderator
  and reason from the audit log.
- **Tags** ([docs](docs/tags.md)): stored texts members post with `!name` or `/tag`, with aliases,
  an owner, a uses counter, an optional embed and placeholders for the caller, the channel, the
  arguments, the date and a random choice. Managers edit them with `/tags` or in the dashboard; the
  dashboard's import and `kei-kun tags import` read Carl-bot's tags, translating its common
  TagScript idioms. Off by default, with a shadow mode.
- **Auto responses** ([docs](docs/autoresp.md)): rules answering messages that match an exact text, a
  start, a word, a part or a regular expression, with captures and placeholders in the response,
  channel lists and a cooldown, and optionally deleting the message. The answer can also be a tag. Made on the dashboard, with a
  test box and an import of Carl-bot's triggers. Rules can also read
  [the text in screenshots and crash logs](docs/imagetext.md) and name the extension a message is about. Off by default, with a shadow mode.
- **Sticky messages** ([docs](docs/sticky.md)): an embed or a text kept at the bottom of a channel,
  posted again once the channel is quiet or after a number of messages. Made on the dashboard. Off by
  default, with a shadow mode.
- **Bot messages** ([docs](docs/botmsg.md)): staff write a text or an embed on the dashboard and the bot posts it in a
  channel they can write in. It can ping one role, and be edited, copied and deleted later. Off by default.
- **Status updates** ([docs](docs/updates.md)): staff keep posts about what is broken in one channel, written on the
  dashboard or with `/update`, changed in place, published to following servers and taken down when it is over. The last line has the versions of the
  extensions a post is about. Off by default.
- **Welcome** ([docs](docs/welcome.md)): one of the server's tags posted for each new member, once they accepted
  the rules where the server asks for that, at most 10 in 10 minutes. Off by default, with a shadow mode.
- **Emoji** ([docs](docs/emoji.md)): staff add emoji from a message (*Add emoji*), pasted emoji or
  their links, 7TV and BTTV links (`/emoji add`), a 7TV search (`/emoji 7tv`), or an image file
  (`/emoji upload`), in Discord or on the dashboard's Emoji page, checked for name, size, format
  and free slots. Members can suggest emoji (`/suggest-emoji`), and staff can put them to a vote.
  The page shows how often each emoji is used.
- **Reports** ([docs](docs/reports.md)): members report a message (*Report to staff*) or a person (`/report`)
  in private; staff get one post with a copy of the message, the reports and a Done button. Off by default.
- **Quotes** ([docs](docs/quotes.md)): members post a message as a picture (*Quote*). Its author can remove it and
  refuse others' quotes. Off by default.
- **Starboard** ([docs](docs/starboard.md)): messages and quotes with enough ⭐, or any reactions, shown in one channel, only where everyone there can read
  the original. Off by default, with a shadow mode.
- **Levels** ([docs](docs/levels.md)): XP for chatting, reward roles, level-up announcements, `/rank` and
  `/leaderboard`, in all or this week, as cards; members pick the look of their own; staff change XP with `/xp`. Imports
  Amari's leaderboard.
- **GitHub** ([docs](docs/github.md)): replies to issue references with the issue's state, `/issue search`,
  hints in support channels when a message names an extension with open issues, and a notice when an issue
  someone asked about is fixed.
- **Issue filing** ([docs](docs/filing.md)): members file GitHub issues with `/issue new` or a button, through
  the repository's own issue forms, as an account of the project's.
- **Extension list** ([docs](docs/extensions.md)): polls Mihon/Tachiyomi extension repositories; `/ext`
  looks an extension up and lists its recent changes, and [announcements](docs/extannounce.md) post what each publish changed.
- **Access** ([docs](docs/access.md)): who may use each command, button and page, and who features leave
  alone, by role.
- **Privacy page** ([docs](docs/dashboard.md#privacy-page)): a public page saying what the bot keeps about
  members, written from the features and settings in use.
- **Dashboard** ([docs](docs/dashboard.md)): a web dashboard with Discord sign-in for staff, showing
  the bot's status and each module's health, and editing every setting.
- **`/status`** ([docs](docs/operations.md#status)): uptime, gateway latency and the
  health of each module, for staff only.

## Quick start

Requires Docker with Compose and a Discord application with a bot token ([setup](docs/setup.md)).

```sh
cp .env.example .env    # set DISCORD_TOKEN, POSTGRES_PASSWORD and the dashboard
docker compose pull && docker compose up -d   # the release image (or: up -d --build from source)
docker compose logs -f kei-kun
```

Open the dashboard, **Add to server**, and pick the server (without the dashboard: the
`invite_url` of the log's `binding: not bound`): the bot binds to it and starts serving it. Setup
continues in the dashboard: channels, roles and each module's settings on its Settings pages
([dashboard](docs/dashboard.md)). Every module starts off. Intents, permissions and going
live: [docs/setup.md](docs/setup.md).

## Documentation

- [Setup](docs/setup.md): Discord application, permissions, configuration, first start, going live
- [Operations](docs/operations.md): running, health, shutdown, backups, Postgres upgrades
- [Configuration](docs/configuration.md): environment variables, settings, settings CLI
- [The command line](docs/cli.md): the dashboard's commands from a shell
- [Commands](docs/commands.md), [cases](docs/cases.md), [anti-spam](docs/antispam.md),
  [logging](docs/logging.md), [tags](docs/tags.md), [auto responses](docs/autoresp.md),
  [sticky messages](docs/sticky.md), [bot messages](docs/botmsg.md), [status updates](docs/updates.md), [welcome](docs/welcome.md), [channel actions](docs/channels.md), [emoji](docs/emoji.md), [reports](docs/reports.md), [quotes](docs/quotes.md), [starboard](docs/starboard.md),
  [text in images and logs](docs/imagetext.md), [levels](docs/levels.md), their [cards](docs/cards.md), [GitHub](docs/github.md),
  [issue filing](docs/filing.md), [extensions](docs/extensions.md),
  [extension announcements](docs/extannounce.md) and the [shadow log](docs/shadowlog.md)
- [Access](docs/access.md): who may use what
- [Architecture](docs/architecture.md), [development](docs/development.md),
  [code standard](docs/code-standard.md), [translating](docs/translating.md),
  [decision records](docs/adr/README.md)

## Development

```sh
make hooks     # once per clone: pre-commit format and lint
make generate  # after editing a queries.sql or a migration
make lint      # format check, go vet, golangci-lint, cmd/handlercheck
make test-db   # all tests against a throwaway Postgres container
make docker    # production image
```

Details: [docs/development.md](docs/development.md).
