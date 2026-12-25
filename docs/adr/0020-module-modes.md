# 0020. Module modes: Off, Shadow, On

- Status: Accepted
- Date: 2026-12-20
- Deciders: the maintainer

## Context

A server moves from other bots to this one feature by feature. For each feature someone must be able to say that it is off,
that it runs beside the old bot without being seen, or that it is live. Each module used to answer that with switches of its
own: two in one module, none in another, and nothing showed what was live.

The set of modules is fixed at the start. Commands, routes, permissions and the order of the message chain are checked then,
before any event arrives ([ADR 0003](0003-module-architecture.md)).

How the modes work in code is in [architecture.md](../architecture.md#module-modes), how to switch them in
[dashboard.md](../dashboard.md#modes-and-the-restart).

## Options

- **Where the mode lives**: a key in each module's settings group fails for modules without one, and an invalid group would
  hide its own mode. Chosen: one group, `modules`, with a key per feature.
- **When a change applies**: switching live means starting and stopping jobs, queues, commands and routes at run time, and
  every check made at the start becomes state. Only Shadow and On live would be two paths, and that switch changes the
  commands too. Chosen: at the next start. Off is then true by construction, and the price is about ten seconds without
  events.
- **Commands in Shadow**: if they answer, members see half a feature, and the old bot's commands are the live ones. Chosen:
  Shadow registers none.

## Decision

### 1. The three modes

- **Off**: nothing of the module runs. A stand-in keeps its name, capabilities and permissions, so grants stay editable and
  the invite link asks for everything a later switch needs. Off wins over invalid settings. For modules whose content can be
  prepared, the dashboard pages work while Off ([ADR 0032](0032-feature-pages.md) §7).
- **Shadow**: the module does everything but write to Discord, and records what it would have done
  ([ADR 0031](0031-shadow-log.md)). It has no commands and no buttons, and never keeps a message from the modules after it.
- **On**: the module runs.

**Shadow is held by the code around the module**, not by the module's care: its Discord client refuses every write, and its
way to post passes only the mod log. A module gets no other access to Discord.

A module that should run but has invalid settings is **Down**, with the problems shown, and the rest of the bot runs.

**A silent switch inside a module** is allowed where one part of it needs a trial of its own: GitHub's issue hints and fix
notices. The module's health names each one that is silent. Any other switch just turns something off, and a trial of it is
the module's Shadow.

### 2. What has a mode

Every feature module has one, Off by default. A fresh installation does nothing until someone turns a feature on.

Shadow is offered by the modules that act on their own: anti-spam, tags, auto responses, sticky messages, levels, GitHub and
extension announcements. Logging, moderation, emoji and extension lookup have only Off and On: they answer commands, or write
nothing but logs.

Shared services, such as access, the extension index and health, have no mode. A feature that is On while a service it needs
isn't set up runs and says what is missing. Turning it on is never refused, so the order of setting up is free.

### 3. The `modules` group

Each key is read by itself: one bad value turns that feature Off and is shown as a problem, and the others keep their mode.
The start never fails on this group. Who may change it is [ADR 0032](0032-feature-pages.md) §6.

### 4. Applying a change

- **The last run is stored** for each module: its mode, and whether it was built. It is saved only once the host has started.
- **A module with work to skip gets `Resume`** before its first start after a time it didn't run. So extension announcements
  that were Off for a week post nothing old. If it fails, the module is Down for this run and the next start tries again.
- **The mod log gets one post** at the start, naming the modes that changed and who changed them.
- **Restarting from the dashboard** is a normal shutdown with an exit code of its own, and Docker starts the container again.
  It is refused where the restart policy wouldn't do so every time, in the first minute, and during a shutdown.
  `RESTART_POLICY` tells the bot which policy its container has.
- What waits in a queue when a module goes Off follows the normal shutdown. Rows kept in the database stay, and each module
  decides in `Resume` what they are worth.

### 5. The dashboard

It shows the mode that runs, and the stored one where they differ, for every feature. The bot reports both, so the page
doesn't have to work it out. The labels of silent switches come from the server: a viewer of the health page may not be
allowed to read the settings.

## Consequences

- One place says what is live.
- Every change of a mode costs a restart. Settings inside a running module stay live.
- A new feature module declares whether it offers Shadow, and a test fails if it doesn't implement what it declares; so does
  the start with Shadow set.
- What a module does while it is Off or Down is missed: XP isn't counted, and messages aren't logged.
