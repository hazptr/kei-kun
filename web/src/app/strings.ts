/**
 * Every string the dashboard shows, by flat ID, in ICU message syntax limited to `{name}`
 * placeholders, so ADR 0007's web slice can move them into catalogs unchanged. Text is put
 * together only here: a render site calls t(id, args) and never concatenates. Server messages (the
 * error envelope's `message`) are shown as they come and are not here.
 */
const messages = {
  "app.name": "Dashboard",
  "app.tagline": "Staff dashboard",

  "signIn.title": "Sign in",
  "signIn.button": "Sign in with Discord",
  "signIn.scope": "Discord data read: ID, name, avatar",
  "signIn.denied": "No dashboard access",
  "signIn.cancelled": "Sign-in cancelled",
  "signIn.expired": "Sign-in expired",
  "signIn.busy": "Sign-in rate limited",
  "signIn.unavailable": "Discord unavailable",
  "signIn.blocked": "Sign-in blocked",
  "signIn.tryLater": "Try again later.",
  "signIn.revoked": "Access revoked",
  "signIn.staffRequired": "Required: owner, Administrator or a staff role.",

  "setup.connecting": "Bot connecting",
  "setup.publicBot": "Public Bot on",
  "setup.publicBotOff": "Turn off Public Bot in the Developer Portal.",
  "setup.notAdded": "Bot not added",
  "setup.notInServer": "Bot not in the server",
  "setup.add": "Add to server",

  "link.newTab": "(opens in a new tab)",
  "link.jump": "Jump",

  "shell.navigation": "Navigation",
  "shell.toggleSidebar": "Toggle sidebar",
  "shell.close": "Close",
  "shell.groupServer": "Server",
  "shell.overview": "Overview",
  "shell.admin": "Admin",
  "shell.signOut": "Sign out",
  "shell.signOutFailed": "Sign-out failed: {error}",
  "shell.theme": "Theme",
  "shell.theme.dark": "Dark",
  "shell.theme.light": "Light",
  "shell.theme.system": "Auto",

  "state.loading": "Loading",
  "state.error": "Error",
  "state.retry": "Retry",
  "state.reload": "Reload",
  "state.notFound": "Not found",
  "state.sectionUnavailable": "Section unavailable",
  "state.discordUnavailable": "Discord unavailable",

  "error.generic": "Error.",
  "error.genericWithId": "Error. Request ID: {requestId}",
  "error.withId": "{message} Request ID: {requestId}",
  "error.network": "Server unreachable",
  "error.badResponse": "Unexpected response: {status}",

  "overview.title": "Overview",
  "overview.refresh": "Refresh",
  "overview.gateway": "Gateway",
  "overview.heartbeat": "Heartbeat: {ms} ms",
  "overview.uptime": "Uptime",
  "overview.uptime.days": "{days}d {hours}h",
  "overview.uptime.hours": "{hours}h {minutes}m",
  "overview.uptime.minutes": "{minutes}m",
  "overview.started": "Started: {when}",
  "overview.modules": "Modules",
  "overview.modulesOk": "{ok} / {total} OK",
  "overview.modulesNotOk": "Degraded: {degraded} · Down: {down}",
  "overview.version": "Version",
  "overview.noModules": "No modules",
  "overview.shadowBanner": "{module} · Shadow mode: on",
  "overview.downBanner": "{module} · Down",
  "overview.field": "{name}: {value}",
  "overview.missing": "Missing: {permissions}",
  "overview.commandsPending": "Commands not registered",
  "overview.grant": "Grant permissions",
  "overview.copyLink": "Copy link",
  "overview.copied": "Copied",
  "overview.copyFailed": "Copy failed",

  "settings.showKeys": "Show keys",
  "settings.revision": "Revision {revision}",
  "settings.via.seed": "seed",
  "settings.via.cli": "cli",
  "settings.via.dashboard": "dashboard",
  "settings.viaWhen": "{via} · {when}",
  "settings.restart": "Restart required",
  "settings.invalid": "Invalid: not in use",
  "settings.problems": "Problems: {count}",
  "settings.conflict": "Conflict: revision {revision} saved elsewhere",
  "settings.conflictUnknown": "Conflict: newer revision saved elsewhere",
  "settings.reload": "Reload",
  "settings.reloadFailed": "Reload failed",
  "settings.changedElsewhere": "Changed elsewhere: {value}",
  "settings.useTheirs": "Use theirs",
  "settings.useTheirsField": "Use theirs for {label}",
  "settings.notSaved": "Not saved",
  "settings.saved": "Saved: revision {revision}",
  "settings.noChanges": "No changes",
  "settings.unsaved": "Unsaved changes: {count}",
  "settings.save": "Save",
  "settings.saving": "Saving",
  "settings.discard": "Discard",
  "settings.saveBar": "Changes",
  "settings.leaveTitle": "Unsaved changes",
  "settings.leave": "Leave",
  "settings.stay": "Stay",
  "settings.noGroups": "No settings",
  "settings.default": "Default: {value}",
  "settings.reset": "Reset",
  "settings.resetField": "Reset {label}",
  "settings.resetQueued": "Unsaved: reset to default",
  "settings.changed": "Unsaved (was {value})",
  "settings.changedRecords": "Unsaved",
  "settings.protected": "Protected",
  "settings.readOnly": "Read-only",
  "settings.scope": "Scope",
  "settings.scopeNone": "No groups",
  "settings.scopeAccess": "Read-only: set in Access",
  "settings.scopeDefault": "Default",
  "settings.on": "On",
  "settings.off": "Off",
  "settings.notSet": "Not set",
  "settings.durationHint": "e.g. 30m, 1h, 2d, 1w",
  "settings.durationUnits": "m/h/d/w",
  "settings.maxLen": "Max: {count} characters",
  "settings.optional": "Optional",
  "settings.clear": "Clear {label}",
  "settings.searchRoles": "Search roles",
  "settings.searchChannels": "Search channels",
  "settings.noMatches": "No matches",
  "settings.addRole": "Add role",
  "settings.addChannel": "Add channel",
  "settings.remove": "Remove {name}",
  "settings.pickerFailed": "List unavailable",
  "settings.items": "Items: {count}",
  "settings.itemsOf": "Items: {count} / {max}",
  "settings.item": "Item {n}",
  "settings.itemField": "{label}, item {n}",
  "settings.addItem": "Add item",
  "settings.moveUp": "Move item {n} up",
  "settings.moveDown": "Move item {n} down",
  "settings.removeItem": "Remove item {n}",
  "settings.unique": "Unique",

  "list.loadMore": "Load more",
  "list.noResults": "No results.",
  "list.rateLimited": "Too many requests.",
  "list.retryIn": "Wait: {seconds} s",
  "list.filters": "Filters",
  "list.clear": "Clear",
  "list.remove": "Remove {name}",
  "list.chip": "{name}: {value}",
  "list.from": "From",
  "list.to": "To",
  "list.badRange": "From is after To.",
  "list.clearSearch": "Clear search",
  "list.noMatches": "No matches",

  "people.left": "Left",
  "people.add": "Add",
  "people.remove": "Remove {name}",
  "people.findMember": "Find member",
  "people.max": "Max: {max}",
  "people.searchFailed": "Search failed",

  "member.title": "Member",
  "member.find": "Find member",
  "member.findShortcut": "/",
  "member.panels": "Member history",
  "member.inServer": "In server",
  "member.left": "Left",
  "member.notInServer": "Not in server",
  "member.joined": "Joined",
  "member.created": "Created",
  "member.copyId": "Copy ID",
  "member.copied": "Copied",
  "member.openInDiscord": "Open in Discord",
  "member.panelFailed": "Panel failed",
  "member.timeline": "Timeline",
  "member.event.joined": "Joined",
  "member.event.left": "Left",
  "member.event.kicked": "Kicked",
  "member.event.banned": "Banned",
  "member.event.unbanned": "Unbanned",
  "member.event.renamed": "Renamed",
  "member.rejoin": "Rejoin",
  "member.bypass": "Verification bypassed",
  "member.pending": "Screening pending",
  "member.renamed": "{before} → {after}",
  "member.case": "Case {number}",
  "member.cases": "Cases",
  "member.allCases": "All cases",
  "member.messages": "Messages",
  "member.allMessages": "All messages",

  "audit.title": "Audit",
  "audit.tabs": "Audit logs",
  "audit.dashboard": "Dashboard",
  "audit.binding": "Binding",
  "audit.member": "Member",
  "audit.change": "Change",
  "audit.section": "Section",
  "audit.allSections": "All",
  "audit.status": "Status",
  "audit.failed": "Failed",
  "audit.when": "When",
  "audit.none": "–",
  "audit.methodRoute": "{method} {route}",
  "audit.action": "Action",
  "audit.server": "Server",
  "audit.bound": "Bound",
  "audit.adopted": "Adopted",
  "audit.unbound": "Unbound",

  "messages.title": "Messages",
  "messages.search": "Search text",
  "messages.kind": "Kind",
  "messages.both": "Both",
  "messages.deleted": "Deleted",
  "messages.edited": "Edited",
  "messages.author": "Author",
  "messages.channel": "Channel",
  "messages.message": "Message",
  "messages.lastDays": "Last {days} days",
  "messages.lastDay": "Last 24 hours",
  "messages.textRange": "Search: at most {days} days.",
  "messages.today": "Today",
  "messages.yesterday": "Yesterday",
  "messages.notCached": "Not cached",
  "messages.bulk": "Bulk",
  "messages.thread": "Thread",
  "messages.view": "View",
  "messages.diff": "Diff",
  "messages.before": "Before",
  "messages.after": "After",
  "messages.openChannel": "Channel",
  "messages.history": "History",
  "messages.expired": "Expired",
  "messages.more": "More",
  "messages.less": "Less",
  "messages.sent": "Sent: {time}",
  "messages.deletedAt": "Deleted: {time}",
  "messages.editedAt": "Edited: {time}",
  "messages.removed": "removed",
  "messages.added": "added",
  "messages.searchChannels": "Search channels",
  "messages.filterBy": "Filter by {name}",
  "mod.cases": "Cases",
  "mod.case": "Case {number}",
  "mod.number": "#{number}",
  "mod.caseHeader": "Case",
  "mod.search": "Search",
  "mod.member": "Member",
  "mod.moderator": "Moderator",
  "mod.action": "Action",
  "mod.source": "Source",
  "mod.active": "Active",
  "mod.reason": "Reason",
  "mod.noReason": "No reason",
  "mod.when": "When",
  "mod.opened": "Opened",
  "mod.ends": "Ends",
  "mod.endsAt": "Ends {when}",
  "mod.expired": "Expired",
  "mod.dm": "DM",
  "mod.edited": "Edited",
  "mod.allCases": "All cases",
  "mod.none": "–",
  "mod.filterMember": "Cases of {name}",
  "mod.queryShort": "Short search: add a member or a range of 90 days at most.",
  "mod.action.warn": "Warn",
  "mod.action.note": "Note",
  "mod.action.timeout": "Timeout",
  "mod.action.untimeout": "Untimeout",
  "mod.action.kick": "Kick",
  "mod.action.ban": "Ban",
  "mod.action.tempban": "Tempban",
  "mod.action.unban": "Unban",
  "mod.action.softban": "Softban",
  "mod.source.bot": "Command",
  "mod.source.antispam": "Anti-spam",
  "mod.source.audit": "Audit log",
  "mod.source.dashboard": "Dashboard",
  "mod.dm.pending": "Pending",
  "mod.dm.sent": "Sent",
  "mod.dm.failed": "Failed",
  "mod.dm.off": "Off",
  "mod.dm.skipped": "Skipped",

  "tags.title": "Tags",
  "tags.search": "Search",
  "tags.new": "New tag",
  "tags.create": "Create",
  "tags.name": "Name",
  "tags.alias": "Alias",
  "tags.aliases": "Aliases",
  "tags.body": "Body",
  "tags.owner": "Owner",
  "tags.uses": "Uses",
  "tags.usesCount": "Uses: {count}",
  "tags.created": "Created",
  "tags.updated": "Updated",
  "tags.editor": "Last editor",
  "tags.needsReview": "Needs review",
  "tags.none": "–",
  "tags.count": "{count} / {max}",
  "tags.edit": "Edit",
  "tags.save": "Save",
  "tags.cancel": "Cancel",
  "tags.delete": "Delete",
  "tags.deleteTitle": "Delete {name}?",
  "tags.addAlias": "Add alias",
  "tags.removeAlias": "Remove alias {name}",

  "module.ok": "OK",
  "module.degraded": "Degraded",
  "module.down": "Down",
  "module.unknown": "Unknown",

  "gateway.connected": "Connected",
  "gateway.notConnected": "Not connected",
  "gateway.connecting": "Connecting",
  "gateway.resuming": "Resuming",
  "gateway.disconnected": "Disconnected",
  "gateway.unknown": "Unknown",

  "counter.handled": "Handled",
  "counter.errors": "Errors",
  "counter.panics": "Panics",
  "counter.queued": "Queued",
  "counter.queuedBytes": "Queued size",
  "counter.kib": "{value} KiB",
  "counter.mib": "{value} MiB",
  "counter.dropped": "Dropped",
  "counter.droppedProtected": "Dropped protected",
  "counter.discarded": "Discarded",
  "counter.jobRestarts": "Job restarts",
} as const;

export type MessageId = keyof typeof messages;

/** A placeholder's value; numbers are formatted for the viewer's locale. */
export type MessageArgs = Readonly<Record<string, string | number>>;

/** The message `id` with its `{name}` placeholders filled from `args`. */
export function t(id: MessageId, args: MessageArgs = {}): string {
  return messages[id].replace(/\{(\w+)\}/g, (whole, name: string) => {
    const v = args[name];
    if (v === undefined) {
      return whole;
    }
    return typeof v === "number" ? v.toLocaleString() : v;
  });
}

// English until ADR 0007's catalogs: "A, B, C".
const listFormat = new Intl.ListFormat("en", { style: "short", type: "unit" });

/** Names joined as a list for a placeholder ("Kick Members, Ban Members"). */
export function list(items: readonly string[]): string {
  return listFormat.format(items);
}

// English until ADR 0007's catalogs, where react-intl's formatRelativeTime takes this over with
// the viewer's locale; every relative time goes through relativeTime.
const relativeFormat = new Intl.RelativeTimeFormat("en", { numeric: "auto" });
const relativeUnits: readonly [Intl.RelativeTimeFormatUnit, number][] = [
  ["year", 365 * 86_400_000],
  ["month", 30 * 86_400_000],
  ["week", 7 * 86_400_000],
  ["day", 86_400_000],
  ["hour", 3_600_000],
  ["minute", 60_000],
];

/** A time relative to `now` (ms) for a placeholder: "2 days ago", "yesterday", "now"; "" when
 * `iso` doesn't parse. */
export function relativeTime(iso: string, now: number): string {
  const at = Date.parse(iso);
  if (Number.isNaN(at)) {
    return "";
  }
  const diff = at - now;
  for (const [unit, ms] of relativeUnits) {
    if (Math.abs(diff) >= ms) {
      return relativeFormat.format(Math.round(diff / ms), unit);
    }
  }
  return relativeFormat.format(0, "minute");
}

/** The sign-in outcomes: the callback's `?signin=` values (ADR 0006 §6) and a revoked session. */
export type SignInOutcome =
  | "denied"
  | "cancelled"
  | "expired"
  | "busy"
  | "unavailable"
  | "blocked"
  | "revoked";

/** Each outcome's title and, for refusals, the requirement. */
export const signInOutcomes: Readonly<
  Record<SignInOutcome, { readonly title: MessageId; readonly detail?: MessageId }>
> = {
  denied: { title: "signIn.denied", detail: "signIn.staffRequired" },
  cancelled: { title: "signIn.cancelled" },
  expired: { title: "signIn.expired" },
  busy: { title: "signIn.busy" },
  unavailable: { title: "signIn.unavailable" },
  blocked: { title: "signIn.blocked", detail: "signIn.tryLater" },
  revoked: { title: "signIn.revoked", detail: "signIn.staffRequired" },
};
