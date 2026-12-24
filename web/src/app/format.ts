import { type MessageId, t } from "./strings";

/** Time since start, the two largest units: "3d 4h", "4h 12m", "12m"; under a minute "0m". */
export function formatUptime(startedAt: string, now: number): string {
  const start = Date.parse(startedAt);
  if (Number.isNaN(start)) {
    return "";
  }
  const total = Math.max(0, Math.floor((now - start) / 60_000));
  const days = Math.floor(total / 1440);
  const hours = Math.floor((total % 1440) / 60);
  const minutes = total % 60;
  if (days > 0) {
    return t("overview.uptime.days", { days, hours });
  }
  if (hours > 0) {
    return t("overview.uptime.hours", { hours, minutes });
  }
  return t("overview.uptime.minutes", { minutes });
}

/** A start time in the viewer's locale and zone: "Dec 9, 12:31". */
export function formatStarted(startedAt: string): string {
  const v = Date.parse(startedAt);
  if (Number.isNaN(v)) {
    return startedAt;
  }
  return new Date(v).toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

/** disgo's gateway status names (gateway.Status.String()). */
export type GatewayState =
  | "Unconnected"
  | "Connecting"
  | "WaitingForHello"
  | "Identifying"
  | "Resuming"
  | "WaitingForReady"
  | "Ready"
  | "Disconnected";

const gatewayLabels: Readonly<Record<GatewayState, MessageId>> = {
  Ready: "gateway.connected",
  Unconnected: "gateway.notConnected",
  Connecting: "gateway.connecting",
  WaitingForHello: "gateway.connecting",
  Identifying: "gateway.connecting",
  WaitingForReady: "gateway.connecting",
  Resuming: "gateway.resuming",
  Disconnected: "gateway.disconnected",
};

function isGatewayState(state: string): state is GatewayState {
  return Object.hasOwn(gatewayLabels, state);
}

/** The gateway state's label: disgo's names folded into a few words, "Unknown" for others. */
export function gatewayLabel(state: string): string {
  return t(isGatewayState(state) ? gatewayLabels[state] : "gateway.unknown");
}

export type Tone = "ok" | "warn" | "bad";

export function gatewayTone(state: string): Tone {
  if (state === "Ready") {
    return "ok";
  }
  return state === "Disconnected" || state === "Unconnected" ? "bad" : "warn";
}

export function moduleTone(state: string): Tone {
  if (state === "ok") {
    return "ok";
  }
  return state === "degraded" ? "warn" : "bad";
}

const moduleLabels: Readonly<Record<string, MessageId>> = {
  ok: "module.ok",
  degraded: "module.degraded",
  down: "module.down",
};

/** A row's state label: OK, Needs attention, Down, or Unknown for anything else. */
export function moduleStateLabel(state: string): string {
  const id = Object.hasOwn(moduleLabels, state) ? moduleLabels[state] : undefined;
  return t(id ?? "module.unknown");
}
