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

  "setup.title": "Bot not in the server",
  "setup.add": "Add to server",
  "setup.connecting": "Bot connecting",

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
  "shell.unavailable": "Unavailable",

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
