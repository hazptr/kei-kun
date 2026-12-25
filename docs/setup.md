# Setup

Deploying kei-kun for one server: the Discord application, the configuration and the first start.
Running it afterwards (health, shutdown, backups, upgrades) is in [operations.md](operations.md).

## Discord application

1. In the [Discord Developer Portal](https://discord.com/developers/applications), create an
   application. Creating it under a developer team keeps it from depending on a single account.
   Use an application for this deployment only: any process started with its token leaves every
   server except its own binding (an unbound one leaves every server it is in), so a development
   copy run with the production token leaves the production server.
2. **Installation** tab: set *Install Link* to *None* (Discord refuses to turn off Public Bot
   while there is one).
3. **Bot** tab: reset the token and store it as `DISCORD_TOKEN` in `.env`. Turn off *Public Bot*:
   then only the application's owner or its team can add the bot, and an unbound bot binds only
   while it is off.
4. Under *Privileged Gateway Intents*, enable:

   | Intent | Used for |
   |---|---|
   | Server Members Intent | join and leave logs; the member cache that nickname and role changes are compared against |
   | Message Content Intent | the message cache, honeypot content, duplicate detection |

   Presence Intent is not used.

5. With the [dashboard](dashboard.md) published and a contact set (General, *Privacy page*; [configuration.md](configuration.md#privacy-page)):
   **General Information** tab, put the address General shows, `https://<your dashboard>/privacy`, in *Privacy Policy URL*.
   Discord asks for one of any app that uses members' data. [What it says](dashboard.md#privacy-page).

## Permissions

The bot builds its own invite link from the permissions its modules declare and is added to the
server through it, from the dashboard or from the command line.

**Log**: an unbound bot (setup mode, [First start](#first-start)) without the dashboard logs
`binding: not bound` with the setup link as `invite_url`.

**Dashboard**: once the bot is bound, the dashboard's sign-in screen reads "Bot not in the server"
with **Add to server** while the bot isn't in the bound server; once it has joined, the screen
turns into the sign-in ([dashboard.md](dashboard.md#first-time-setup)). In setup mode it serves
the setup link instead: "Bot not added" with **Add to server** while Public Bot is off, "Public
Bot on" without it ([dashboard.md](dashboard.md#the-app)).

**Command line**: once the bot has started (it runs the migrations),

```sh
docker compose exec kei-kun /kei-kun invite
```

prints the bound server's link

```
https://discord.com/oauth2/authorize?client_id=<application ID>&scope=bot+applications.commands&permissions=<integer>&guild_id=<server ID>&disable_guild_select=true
```

or, with no server bound, the setup link (without `guild_id` and `disable_guild_select`: Discord's
invite screen asks for the server) and `not bound` on stderr.

Opening it as a member with *Manage Server* adds the bot to that server with the scopes `bot` and
`applications.commands` and the permissions below on the bot's managed role. The command reads the
application ID from the token (its first segment; for applications created before 2016 the two can
differ) and the binding from the database (`DATABASE_URL`, one attempt), with no connection to
Discord, so it works before the bot has ever joined. The dashboard and the log build the same
links.

The link grants the permissions on first invite; afterwards, if the bot's role lacks a permission,
edit the bot's role. A bot that starts while Discord refuses its commands stays up and logs one warning, `not in the
server or the bot lacks the applications.commands scope`, with `guild_id` and `invite_url`; it registers the commands once it is added. Until then the link is in the log and, with the
dashboard on, behind the sign-in screen's Add to server; `/status` needs the commands. The
*Permissions* row of `/status` and the
dashboard's status compare the bot's server-wide permissions (its roles and `@everyone`;
Administrator grants all) with the required set: `OK`, or `Degraded` with `Missing: Kick Members,
Ban Members` and the link ([operations.md](operations.md#status)); the dashboard's overview shows
the missing names with **Grant permissions**, and `/status` links it.

The required set, for reference:

| Permission | Module | Used for |
|---|---|---|
| View Channels | every module below but `emoji` | posting in a channel; the messages logging caches and anti-spam watches; channel actions |
| Send Messages | `logpost`, `antispam`, `mod`, `tags`, `autoresp`, `sticky`, `levels`, `github`, `extannounce`, `extlookup` | log posts; the honeypot notice; `/lock`; tags; auto responses; sticky messages; level-up announcements; replies to issue references; extension announcements; answers posted with *Post here* |
| Embed Links | the same but `antispam` and `mod` | the embeds of those messages |
| Attach Files | `logpost`, `antispam`, `tags`, `levels`, `github`, `extannounce`, `extlookup` | bulk-delete transcripts; the honeypot notice's card; answers posted with *Post here*; `changes.md` of a long announcement |
| Read Message History | `logpost`, `antispam`, `mod`, `tags`, `autoresp`, `sticky`, `github` | replying to a message; the honeypot notice; finding the messages of `/purge` |
| Send Messages in Threads | `github`, `tags`, `autoresp`, `levels`, `extlookup`, `mod` | replies to issue references, tags, auto responses, level-up announcements and answers posted with *Post here* in threads; `/lock` |
| Create Public Threads, Create Private Threads | `mod` | `/lock`: a bot can only change the permissions it has |
| Manage Messages | `antispam`, `tags`, `autoresp`, `mod` | deleting duplicate-spam copies and repeated honeypot messages; deleting the prefix commands of tags and the matched messages of auto responses set to; `/purge` |
| Manage Channels | `mod` | `/slowmode` |
| Manage Threads | `mod` | `/slowmode`, `/lock` and `/unlock` in a thread; purging a private thread from the dashboard |
| Kick Members | `mod` | `/kick` |
| Ban Members | `antispam`, `mod` | honeypot ban and softban; `/ban`, `/tempban`, `/softban`, `/unban`, ending temporary bans |
| Moderate Members | `antispam`, `mod` | duplicate-spam timeouts; `/timeout`, `/untimeout` |
| View Audit Log | `modlog`, `mod` | moderator and reason of bans, kicks and timeouts; cases for what is done outside the bot; noticing a temporary ban changed by hand |
| Create Expressions | `emoji` | adding emoji (`/emoji`, *Add emoji*, the Emoji page) |
| Manage Expressions | `emoji` | renaming, restricting to roles and deleting emoji (`/emoji-manage`, the Emoji page), the bot's own included |
| Manage Roles | `levels`, `mod` | giving and removing level reward roles; changing a channel's permissions for `/lock`, `/unlock` and `/lockdown` |

Permission integer: `10292083944598`. The invite doesn't depend on the settings: it asks for every
module's permissions whatever their modes, so turning a module on later needs no new invite. The
Overview's *Permissions* row checks only the modules that run.

The bot also needs to see the honeypot channel and every channel it watches, to send messages, attach
files and read message history in the honeypot channel (the [honeypot notice](antispam.md#honeypot-notice)),
and to post in the log channels; channel overrides that deny these take precedence and aren't part
of the check yet. [Channel actions](channels.md#who-may-and-where) check the channel they act in, and need
Connect in a voice channel. A denied notice permission shows in anti-spam's health (`Missing: Send
Messages`, or whichever is).

## Role order

Discord doesn't let a bot kick, ban or time out a member whose highest role is at or above the bot's
own, nor give or remove a role at or above its highest role. In *Server Settings → Roles*, place the
bot's role above every role it may act on and above every level reward role. A reward role at or
above the bot's, managed by an integration, or deleted is skipped and named in the `levels` health
([levels.md](levels.md#role-rewards)).

Anti-spam's *Alert role* only notifies when the role is mentionable (*Allow anyone to @mention this
role*) or the bot has Mention Everyone; otherwise duplicate-spam alerts are posted without the ping.

## Configuration

Copy `.env.example` to `.env`. Required: `DISCORD_TOKEN` and `POSTGRES_PASSWORD`. The server is
chosen in Discord's invite screen ([First start](#first-start)), not in `.env`.

The features need their channels: the log channels and the honeypot channel, set with the settings
CLI once the bot is bound ([Settings](#settings)). IDs are copied in Discord with Developer Mode on
(right-click → Copy ID).

Who may use what is the `access` settings group ([Access](#access), [access.md](access.md)); the
server owner and members with Administrator hold everything.

Every variable, its default and its limits: [configuration.md](configuration.md).

## GitHub token

The GitHub module ([configuration.md](configuration.md#github)) reads public repositories only and
needs a token to request anything. A fine-grained personal access token with no permissions is
enough:

1. GitHub → Settings → Developer settings → Personal access tokens → Fine-grained tokens →
   Generate new token.
2. Resource owner: the account itself. Expiration: as the account's policy allows; an expired token
   shows as `GitHub token rejected` in health.
3. Repository access: **Public repositories** (read-only access to every public repository).
   Permissions: none.
4. Generate the token and put it in `.env` as `GITHUB_TOKEN`, or in a file named by
   `GITHUB_TOKEN_FILE` (a Docker secret). Not both.

This token only reads. The account issues are filed as gets a token of its own, connected on the
dashboard: [filing.md](filing.md#setup).

The rate limit (5000 requests an hour) belongs to the token and is shared by everything using it; a
token used by the bot alone keeps it for the bot. Without a token the module stays idle and, once
repositories are configured, reports `No GitHub token. Set GITHUB_TOKEN`.

## First start

```sh
docker compose pull && docker compose up -d
docker compose logs -f kei-kun
```

This runs the release image `ghcr.io/hazptr/kei-kun` at `KEIKUN_VERSION` from `.env` (default
`latest`; pin a version such as `1.2.3` in production). To run this checkout instead, build it:
`docker compose up -d --build`.

The bot needs a restart policy: keep `restart: unless-stopped` from `compose.yaml` (or its
equivalent in your own deployment), so the process comes back after it exits.

On start the bot waits for Postgres and applies the embedded migrations. With no server stored it
runs in **setup mode**: it connects to the gateway, serves no server, and offers the setup link
(also `kei-kun invite`): on the dashboard when it is on ([dashboard.md](dashboard.md#setup-mode)),
else in the log as `binding: not bound` with `invite_url`. Every server the bot is already in is
left (`binding: left server`, reason `joined_before_check`).

Open the link and pick the server. The bot binds to the first server it is added to once an
application check has answered with Public Bot off (`binding: bound`), leaves every other one
(`other_server`), and starts serving it without a restart: it builds its modules, registers the
slash commands as guild commands there and logs `binding: server` and `running`. An add made while
Public Bot is on is left (`public_bot`); one made before the first check answered, or after a
failed check, is left (`joined_before_check`), and one whose check at the decision fails is left
(`check_failed`); add the bot again. Later starts read the server from the
database ([configuration.md](configuration.md#server)).

A bound bot that isn't in its server stays up and registers the commands once it is added
([Permissions](#permissions)).

## Settings

The settings (access groups, log channels, anti-spam and logging) live in the database. A server bound
in setup mode starts from the defaults (every feature module Off, logs off); its variables in `.env` are
ignored, with a warning each. Settings are changed on the dashboard's Settings pages
([dashboard.md](dashboard.md)) or with the settings CLI
([configuration.md](configuration.md#settings-cli)):

```sh
docker compose exec kei-kun /kei-kun settings show
docker compose exec kei-kun /kei-kun settings set <group> <key> <value>
docker compose restart kei-kun
```

## Access

On a fresh install only the server owner and Administrators are staff, and the Moderators group is
empty. Fill both on the first run, on the dashboard's Access page (*Groups*: Staff's roles, then
Moderators'; [access.md](access.md#the-access-page)), signed in as the owner or an Administrator.
Changes there apply at once. Without the dashboard, use the CLI and restart
([access.md](access.md#the-access-settings-group)):

```sh
docker compose exec kei-kun /kei-kun settings set access staff_roles '<role ID> <role ID>' moderator_roles '<role ID>'
docker compose restart kei-kun
docker compose exec kei-kun /kei-kun access check <user ID>
```

Staff hold the dashboard, `/status`, the case commands and the settings, and are skipped by
anti-spam and protected from the mod commands; Moderators are staff and also warn, note, time out,
kick and ban (the last three also by hand: whoever Discord lets do it). Until Moderators has roles,
only the owner and Administrators can `/warn` and `/note`. `access check` prints what a member
holds and why.

## Going live

Every feature module starts **Off** on a fresh install: the bot connects, serves the dashboard and
`/status`, and does nothing else. Turn a feature on from its page on the dashboard, with the
switch beside its name: Off, On, and Shadow where the module has it
([architecture.md](architecture.md#module-modes)). A change applies at the next start: a notice
names the changes that wait and offers **Restart** to whoever holds
`dashboard.features`, when `RESTART_POLICY` lets Docker start the bot again
([operations.md](operations.md#restart)).

A safe order: logging (`modlog`) and moderation (`mod`) On; anti-spam in **Shadow** first: it
detects, records and posts alerts titled `… skipped (Shadow)`, and takes no action on Discord
([antispam.md](antispam.md#shadow-mode)); once its alerts look right, switch it On. Tags, auto responses, sticky messages, levels,
GitHub and extension announcements have a Shadow too, for running beside an older bot: they log
what they would send and send nothing, and register no commands ([tags.md](tags.md#modes),
[autoresp.md](autoresp.md#modes), [sticky.md](sticky.md#modes), [levels.md](levels.md#modes), [github.md](github.md#modes), [extannounce.md](extannounce.md#modes)).
On, they answer and post right after the restart, so beside an older bot use Shadow.
Without the dashboard:

```sh
docker compose exec kei-kun /kei-kun settings set modules modlog on mod on antispam shadow
docker compose restart kei-kun
```

