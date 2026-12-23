import { useMutation, useQuery } from "@tanstack/react-query";
import { useId, useState } from "react";
import type { NewButton, Button as Posted } from "@/api/gen/filing";
import type { Channels } from "@/api/gen/settingsapi";
import { useApi } from "@/app/api";
import { onceId } from "@/app/once";
import { pollEvery, slowPollMs } from "@/app/query";
import { t } from "@/app/strings";
import { fieldErrors } from "@/components/field-errors";
import { Labelled, Problem } from "@/components/form";
import { channelsKind, listStatus, SinglePicker } from "@/components/picker";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { channelsKey, channelsPath } from "@/sections/settings/model";
import { buttonPath } from "./filings-model";

/** Discord's numbers of the channels the message goes to: text and announcements. */
const postable = [0, 5];

/** Posts the message whose button opens filing. */
export function ButtonCard() {
  const api = useApi();
  const id = useId();
  const [channel, setChannel] = useState<string | null>(null);
  // The same press sent again after a lost answer posts nothing twice; the next one is another.
  const [once, setOnce] = useState(onceId);
  const channels = useQuery({
    queryKey: channelsKey,
    queryFn: ({ signal }) => api.get<Channels>(channelsPath, signal),
    refetchInterval: pollEvery(slowPollMs),
  });
  const post = useMutation({
    mutationFn: (body: NewButton) => api.send<Posted>("POST", buttonPath, body),
    onSuccess: () => setOnce(onceId()),
  });
  const refused = fieldErrors(post.error).channel;
  const label = t("github.channel");
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("github.button")}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <Labelled id={id} label={label} errors={refused} group>
          <SinglePicker
            {...channelsKind(channels.data?.channels ?? [], postable, listStatus(channels))}
            id={id}
            labelId={`${id}-label`}
            label={label}
            invalid={refused !== undefined}
            describedBy={refused === undefined ? undefined : `${id}-problem`}
            value={channel}
            onChange={(v) => {
              setChannel(v);
              setOnce(onceId());
              post.reset();
            }}
          />
        </Labelled>
        {post.isError && refused === undefined && <Problem error={post.error} />}
        <div className="flex flex-wrap items-center gap-3">
          <Button
            variant="outline"
            size="sm"
            disabled={channel === null || post.isPending}
            onClick={() => channel !== null && post.mutate({ channel, once })}
          >
            {t("github.post")}
          </Button>
          <span role="status" className="text-sm">
            {post.isSuccess && (
              <a
                href={post.data.url}
                target="_blank"
                rel="noopener noreferrer"
                className="underline underline-offset-4"
              >
                {t("github.posted")} <span className="sr-only">{t("link.newTab")}</span>
              </a>
            )}
          </span>
        </div>
      </CardContent>
    </Card>
  );
}
