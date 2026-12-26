# The command line

Everything the dashboard does has a command ([ADR 0043](adr/0043-local-api.md)). The commands run in the bot's container and go to the
running bot: the same checks, applied at once, marked `CLI` in the [audit trail](dashboard.md#audit-trail). They work without
`DASHBOARD_BASE_URL`. `settings`, `bind`, `unbind`, `invite` and `healthcheck` also work while the bot is down
([settings CLI](configuration.md#settings-cli)).

The examples leave out the start of the line:

```sh
alias kk='docker compose exec -T kei-kun /kei-kun'
```

## Finding a command

```sh
kk --help                 # every feature and command
kk autoresp --help        # one feature's commands
kk autoresp add --help    # one command's flags
```

A feature that is Off has no commands.

## Examples

```sh
# auto responses
kk autoresp add --name hello --pattern hello --response 'Hi!' --only-in channel:general
kk autoresp edit hello --cooldown 30s
kk autoresp delete hello --yes

# tags; a long text from a file
kk tags edit faq --content - < faq.md
kk tags edit faq --embed null
kk tags export > tags.json
kk tags import --dry-run < tags.json
kk tags import --yes < tags.json

# stickies and settings
kk sticky edit channel:rules --every 20
kk settings set modules antispam shadow

# moderation
kk mod cases list --member 1215000000000000001
kk mod cases reason 42 'Spam in several channels'
kk mod members timeout 1215000000000000001 --duration 1h --reason spam --by 1215000000000000002
kk mod members ban 1215000000000000001 --reason spam --yes
kk mod channels purge preview channel:general --count 20    # shows what would go, and a token
kk mod channels purge channel:general <token> --yes

# who may do what
kk access check 1215000000000000001
kk access edit --moderator-roles role:Mods --yes
```

## Who acts

Without `--by` the bot acts as an administrator. `--by <user ID>` acts as that member, with what they may do now: their
permissions, their rank over the member they moderate and the channels they see. For an action on a member without `--by`, the bot's
own roles count: it can warn only if it is in Moderators or an Administrator. A preview is confirmed by whoever asked for it.

## `--yes`

Deleting, and whatever is hard to undo or changes who may do what, needs `--yes`. Without it nothing is done, and the
command says which member it would be about.

## Values

- **What it is about** is an ID or a name: a rule's or tag's name, `channel:rules`, `role:Mods`. A name several have is refused with
  their IDs. Members go by ID. A role's ID where a channel goes is refused, and the reverse.
- **Flags** may be shortened while only one fits (`--resp`). A field in an object also goes by its own name (`--title` or `--embed-title`).
- **Lists** have commas (`--only-in 1,2`) and are replaced whole. A switch is `--reply` or `--reply=false`. A colour may be `0xff8800`. An
  object is JSON: `--embed '{"title": "…"}'`.
- **`-`** reads the value from standard input. `docker compose exec` needs `-T` for that, `docker exec` needs `-i`.
- **To clear** a text give `''`, a list, an object or a number `null`. An empty value for anything but a text is refused, so a variable
  that isn't set never opens a list to everyone. Quote variables: `--response "$TEXT"`.
- A value that starts with `--` is written `--content=--…`, and the word null `--content=null`.
- **A secret** is only read from standard input and never shown: `kk github account check --targets owner/name --token -`. So that it stays out of
  files and the shell's history: `read -rs T; printf %s "$T" | kk github account set --token - …`.

An edit changes the fields it is given and prints the old values with `-` and the new with `+`. An object in a list of JSON (`access edit
--grants`, `--scopes`, `--groups`) replaces the whole one, so it needs all its fields; `[]` is none. If somebody changed the record in the
meantime, nothing is written. A new record takes the dashboard's defaults, and a missing number is refused.

## Files

A command with `< file` in its usage reads it from standard input. It is read whole before anything is sent; JSON that ended early is
refused. An export goes out as it is.

## What the answer means

A change to a member starts with who it is: `member: 1215… (ana)`, or `(not in the server)`. Tables cut long values; `--json` prints the
whole answer as the bot gave it. Results go to standard output, failures to standard error.

| Exit | Meaning |
|---|---|
| `0` | Done as typed. |
| `1` | Refused or failed, or done only in part; also when no bot runs. |
| `2` | The command line is wrong. Nothing was sent. |

- `left out: conflicts: 2 (the rest is done)`: the command did all but this. `nothing done: …`: it did nothing.
- `not kept: --embed-footer-icon-url`: the bot dropped a value, the rest is saved. It also tidies texts (white space at the end, `60m`
  as `1h`), which isn't an error.
- **It may have been done.** When the bot's or Discord's answer is lost, the command says so. Look before you repeat it. Some print
  `the same with --once … doesn't do it twice, unless the bot restarted`: repeat it with that flag. After a restart, look first.
- `state: running`: a long purge or lock goes on in the bot. `kk mod channel-actions show <ID>` tells how it went.
