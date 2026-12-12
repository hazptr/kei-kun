# Setup

Deploying kei-kun for one server: the Discord application, the configuration and the first start.
Running it afterwards (health, shutdown, backups, upgrades) is in [operations.md](operations.md).

## Discord application

1. In the [Discord Developer Portal](https://discord.com/developers/applications), create an
   application. Creating it under a developer team keeps it from depending on a single account.
2. **Bot** tab: reset the token and store it as `DISCORD_TOKEN` in `.env`. Turn off *Public Bot*.
3. Under *Privileged Gateway Intents*, enable:

   | Intent | Used for |
   |---|---|
   | Server Members Intent | join and leave logs; the member cache that nickname and role changes are compared against |
   | Message Content Intent | the message cache, honeypot content, duplicate detection |

   Presence Intent is not used.

## Permissions

The bot builds its own invite link from the permissions its modules declare and is added to the
server through it, from the dashboard or from the command line.

**Dashboard**: configure the dashboard ([dashboard.md](dashboard.md#turning-it-on)) and start the
bot ([First start](#first-start-and-seeding)) before it is in the server. The dashboard's
sign-in screen then reads "Bot not in the server" with **Add to server**, which opens the link;
once the bot has joined, the screen turns into the sign-in
([dashboard.md](dashboard.md#first-time-setup)).

**Command line**: once the bot has started (the first start stores `GUILD_ID` as the bound
server),

```sh
docker compose exec kei-kun /kei-kun invite
```

prints a link of the form

```
https://discord.com/oauth2/authorize?client_id=<application ID>&scope=bot+applications.commands&permissions=<integer>&guild_id=<GUILD_ID>&disable_guild_select=true
```

Opening it as a member with *Manage Server* adds the bot to that server with the scopes `bot` and
`applications.commands` and the permissions below on the bot's managed role. The command reads the
application ID from the token (its first segment; for applications created before 2016 the two can
differ) and the bound server from the database (`DATABASE_URL`, one attempt), with no connection
to Discord, so it works before the bot has ever joined. With no server bound it fails: `not bound
(bot not added yet)`. The dashboard builds the same link.

The link grants the permissions on first invite; afterwards, if the bot's role lacks a permission,
edit the bot's role. A bot that starts while Discord refuses its commands stays up and logs one warning, `not in the
server, GUILD_ID is wrong, or the bot lacks the applications.commands scope`, with `guild_id` and
`invite_url`; it registers the commands once it is added. Until then the link is in the log and, with the
dashboard on, behind the sign-in screen's Add to server; `/status` needs the commands. The
`permissions` row of `/status` and the
dashboard's status compare the bot's server-wide permissions (its roles and `@everyone`;
Administrator grants all) with the required set: `OK`, or `Degraded` with `Missing: Kick Members,
Ban Members` and the link ([operations.md](operations.md#status)); the dashboard's overview shows
the missing names with **Grant permissions**.

The required set, for reference:

| Permission | Module | Used for |
|---|---|---|
| View Channels | `logpost`, `modlog`, `antispam` | log posts; the messages logging caches and anti-spam watches |
| Send Messages, Embed Links, Attach Files, Read Message History | `logpost` | log posts and bulk-delete transcripts |
| Manage Messages | `antispam` | deleting duplicate-spam copies and repeated honeypot messages |
| Kick Members | `mod` | `/kick` |
| Ban Members | `antispam`, `mod` | honeypot ban and softban; `/ban`, `/softban`, `/unban` |
| Moderate Members | `antispam`, `mod` | duplicate-spam timeouts; `/timeout`, `/untimeout` |
| View Audit Log | `modlog` | moderator and reason of bans, kicks and timeouts |

Permission integer: `1099511753862`. The set doesn't depend on the settings: a module needs its
permissions whether or not its actions or shadow mode are on.

The bot also needs to see the honeypot channel and every channel it watches, and to post in the log
channels; channel overrides that deny these take precedence and aren't part of the check yet.

## Role order

Discord doesn't let a bot kick, ban or time out a member whose highest role is at or above the bot's
own. In *Server Settings → Roles*, place the bot's role above every role it may act on.

`ANTISPAM_ALERT_ROLE_ID` only notifies when the role is mentionable (*Allow anyone to @mention this
role*) or the bot has Mention Everyone; otherwise duplicate-spam alerts are posted without the ping.

## Configuration

Copy `.env.example` to `.env`. Required: `DISCORD_TOKEN`, `GUILD_ID` and `POSTGRES_PASSWORD`. The
features need their channels: the log channels (`LOG_CHANNEL_ID` or the per-category variables) and
`HONEYPOT_CHANNEL_ID`. IDs are copied in Discord with Developer Mode on (right-click → Copy ID).

Staff are the server owner, members with Administrator and the roles in `STAFF_ROLE_IDS`. Staff can
use `/status` and are never acted on by anti-spam.

Every variable, its default and its limits: [configuration.md](configuration.md).

## First start and seeding

```sh
docker compose up -d --build
docker compose logs -f kei-kun
```

On start the bot waits for Postgres, applies the embedded migrations, starts its modules, registers
the slash commands as guild commands for the bound server and connects to the gateway. The first
start stores `GUILD_ID` as the bound server; later starts read it from the database
([configuration.md](configuration.md#server)). A bot that isn't
in the server yet stays up and registers the commands once it is added
([Permissions](#permissions)).

The settings (staff roles, log channels, anti-spam and logging) live in the database. Their variables
in `.env` seed it on the first start only. After that, editing a seeded variable in `.env` has no
effect: the stored values apply, a variable that differs is ignored with a warning in the log, and settings are changed with the settings CLI ([configuration.md](configuration.md#settings-cli)):

```sh
docker compose exec kei-kun /kei-kun settings show
docker compose exec kei-kun /kei-kun settings set <group> <key> <value>
docker compose restart kei-kun
```

## Going live

Anti-spam starts in shadow mode (`SHADOW_MODE`, default `true`): it detects, records and posts
alerts titled `… skipped (shadow mode)`, and takes no action on Discord
([antispam.md](antispam.md#shadow-mode)). To have it act, turn shadow mode off:

```sh
docker compose exec kei-kun /kei-kun settings set antispam shadow false
docker compose restart kei-kun
```

`SHADOW_MODE=false` in `.env` only applies to a first start.
