import { useQuery } from "@tanstack/react-query";
import { type Description, PathDescription } from "@/api/gen/settingsapi";
import { useApi } from "@/app/api";
import { ErrorState } from "@/app/states";
import { t } from "@/app/strings";
import { Skeleton } from "@/components/ui/skeleton";
import type { PreviewProps } from "./form";

export const descriptionPath = `/api/m/settings${PathDescription}`;

/** The description Discord has, while the setting is empty: asked once each time it is shown. */
export function BotDescription({ setting }: PreviewProps) {
  const api = useApi();
  const text = setting("bot_description");
  const unset = typeof text !== "string" || text.trim() === "";
  const current = useQuery({
    queryKey: ["settings", "botDescription"],
    queryFn: ({ signal }) => api.get<Description>(descriptionPath, signal),
    enabled: unset,
    staleTime: 0,
    refetchInterval: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  if (!unset) {
    return null;
  }
  // An earlier answer isn't what Discord has now: a save may have come in between.
  if (current.isFetching || current.isPending) {
    return <Skeleton className="h-16 w-full" />;
  }
  if (current.isError) {
    return <ErrorState error={current.error} onRetry={() => void current.refetch()} />;
  }
  return (
    <figure className="flex flex-col gap-1 rounded-lg border bg-muted/50 p-4 text-sm">
      <figcaption className="text-muted-foreground text-xs">
        {t("settings.inDiscordNow")}
      </figcaption>
      <p className="whitespace-pre-wrap break-words">
        {current.data.description === "" ? t("settings.notSet") : current.data.description}
      </p>
    </figure>
  );
}
