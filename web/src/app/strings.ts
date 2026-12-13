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
  "signIn.denied": "Not staff",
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
  "settings.adminOnly": "Admin only",
  "settings.readOnly": "Read-only: owner and Administrators only",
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
  "audit.from": "From",
  "audit.to": "To",
  "audit.badRange": "From is after To.",
  "audit.when": "When",
  "audit.none": "–",
  "audit.methodRoute": "{method} {route}",
  "audit.filterMember": "Filter by {id}",
  "audit.action": "Action",
  "audit.server": "Server",
  "audit.bound": "Bound",
  "audit.adopted": "Adopted",
  "audit.unbound": "Unbound",

  "messages.title": "Messages",
  "messages.search": "Search text",
  "messages.clearSearch": "Clear search",
  "messages.kind": "Kind",
  "messages.both": "Both",
  "messages.deleted": "Deleted",
  "messages.edited": "Edited",
  "messages.author": "Author",
  "messages.channel": "Channel",
  "messages.from": "From",
  "messages.to": "To",
  "messages.message": "Message",
  "messages.lastDays": "Last {days} days",
  "messages.lastDay": "Last 24 hours",
  "messages.badRange": "From is after To.",
  "messages.textRange": "Search: at most {days} days.",
  "messages.today": "Today",
  "messages.yesterday": "Yesterday",
  "messages.notCached": "Not cached",
  "messages.bulk": "Bulk",
  "messages.left": "Left",
  "messages.thread": "Thread",
  "messages.view": "View",
  "messages.diff": "Diff",
  "messages.before": "Before",
  "messages.after": "After",
  "messages.jump": "Jump",
  "messages.openChannel": "Channel",
  "messages.history": "History",
  "messages.expired": "Expired",
  "messages.more": "More",
  "messages.less": "Less",
  "messages.sent": "Sent: {time}",
  "messages.deletedAt": "Deleted: {time}",
  "messages.editedAt": "Edited: {time}",
  "messages.findMember": "Find member",
  "messages.add": "Add {name}",
  "messages.addLeft": "Add {name}, left",
  "messages.removed": "removed",
  "messages.added": "added",
  "messages.searchChannels": "Search channels",
  "messages.noMatches": "No matches",
  "messages.filterBy": "Filter by {name}",
  "messages.maxValues": "Max: {max}",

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
  "counter.dropped": "Dropped",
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
