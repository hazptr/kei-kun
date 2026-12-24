import { useQuery } from "@tanstack/react-query";
import { useEffect } from "react";
import type { Brand } from "@/api/gen/dashboard";
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import { useApi } from "./api";
import { avatarUrl, defaultAvatarUrl } from "./avatar";
import { brandKey, brandPollMs, brandRefetchMs } from "./query";
import { t } from "./strings";

/** localStorage key of the last known brand, shown at once on the next load. */
export const brandStorageKey = "kei-brand";

/** How long the initial waits for a cached avatar before showing, so it doesn't flash. */
const fallbackDelayMs = 600;

/** The bot as the dashboard shows it. */
export interface BotBrand {
  readonly name: string;
  /** Avatar image URL at `size` px; "" while the bot isn't known. */
  readonly avatar: (size: number) => string;
  /** The bot has a privacy page. */
  readonly privacy: boolean;
}

function readStored(): Brand | undefined {
  try {
    const v = window.localStorage.getItem(brandStorageKey);
    if (v === null) {
      return undefined;
    }
    const b = JSON.parse(v) as Partial<Brand>;
    return b.known === true &&
      typeof b.id === "string" &&
      typeof b.name === "string" &&
      typeof b.avatar === "string" &&
      typeof b.discriminator === "string"
      ? (b as Brand)
      : undefined;
  } catch {
    return undefined;
  }
}

function store(b: Brand): void {
  if (!b.known) {
    return;
  }
  try {
    window.localStorage.setItem(brandStorageKey, JSON.stringify(b));
  } catch {
    // Storage refused (private mode, quota): the next load starts from the placeholder.
  }
}

/**
 * The bot's name and avatar from the public /api/brand, shown from the last load's copy until it
 * answers: the placeholder name and no image until known (asked every 5 s until then), then asked
 * every 5 minutes for a new name or avatar. A failure isn't retried; the next poll asks again.
 */
export function useBrand(): BotBrand {
  const api = useApi();
  const { data } = useQuery({
    queryKey: brandKey,
    queryFn: async ({ signal }) => {
      const b = await api.brand(signal);
      store(b);
      return b;
    },
    placeholderData: readStored,
    retry: false,
    // A component mounting after a failure waits for the next poll too.
    retryOnMount: false,
    staleTime: brandRefetchMs,
    refetchInterval: (q) => (q.state.data?.known === true ? brandRefetchMs : brandPollMs),
  });
  const privacy = data?.privacy === true; // absent in a copy stored before there was one
  if (data === undefined || !data.known) {
    return { name: t("app.name"), avatar: () => "", privacy };
  }
  return {
    name: data.name === "" ? t("app.name") : data.name,
    avatar: (size) =>
      data.avatar === "" ? defaultAvatarUrl(data.id, data.discriminator) : avatarUrl(data, size),
    privacy,
  };
}

/** Keeps document.title on the bot's name and the tab icon on its avatar. */
export function BrandHead() {
  const { name, avatar } = useBrand();
  const icon = avatar(64);
  useEffect(() => {
    document.title = name;
  }, [name]);
  useEffect(() => {
    const link = document.querySelector<HTMLLinkElement>("link[rel=icon]");
    if (link !== null && icon !== "") {
      link.href = icon;
    }
  }, [icon]);
  return null;
}

/** The bot's avatar; its initial while the image loads, fails or the bot isn't known. */
export function BotAvatar({ className }: { readonly className?: string }) {
  const { name, avatar } = useBrand();
  const src = avatar(128);
  return (
    <Avatar aria-hidden className={className}>
      {src !== "" && <AvatarImage src={src} />}
      <AvatarFallback
        delayMs={src === "" ? undefined : fallbackDelayMs}
        className="bg-linear-to-br from-indigo-500 to-violet-500 font-semibold text-white"
      >
        {([...name][0] ?? "").toUpperCase()}
      </AvatarFallback>
    </Avatar>
  );
}
