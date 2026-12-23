import { useQuery } from "@tanstack/react-query";
import { Tag as TagIcon } from "lucide-react";
import { type TagRef, TagStateMissing, TagStateReady, type Tags } from "@/api/gen/autoresp";
import { useApi } from "@/app/api";
import { pollEvery, slowPollMs } from "@/app/query";
import { t } from "@/app/strings";
import { Labelled } from "@/components/form";
import { listStatus, SinglePicker } from "@/components/picker";
import { noTag, tagLabel, tagsKey, tagsPath } from "./model";

/** The tag a rule answers with: a searchable list of those the viewer may use. `stored` is the
 * saved rule's, shown though the viewer may not pick it. */
export function TagField({
  id,
  value,
  stored,
  errors,
  onChange,
}: {
  readonly id: string;
  readonly value: number;
  readonly stored: TagRef | null;
  readonly errors: readonly string[] | undefined;
  readonly onChange: (tagId: number) => void;
}) {
  const api = useApi();
  const query = useQuery({
    queryKey: tagsKey,
    queryFn: ({ signal }) => api.get<Tags>(tagsPath, signal),
    refetchInterval: pollEvery(slowPollMs),
  });
  const { data } = query;
  const tags = data?.tags ?? [];
  const nameOf = (tag: string) => {
    const found = tags.find((x) => String(x.id) === tag);
    if (found !== undefined) {
      return found.name;
    }
    if (stored !== null && String(stored.id) === tag) {
      return tagLabel(stored);
    }
    const state = data?.state ?? TagStateReady;
    return tagLabel({ name: "", state: state === TagStateReady ? TagStateMissing : state });
  };
  const marker = <TagIcon aria-hidden className="size-4 shrink-0 text-muted-foreground" />;
  return (
    <Labelled id={id} group label={t("autoresp.tag")} errors={errors}>
      <SinglePicker
        id={id}
        labelId={`${id}-label`}
        label={t("autoresp.tag")}
        value={value === noTag ? null : String(value)}
        onChange={(v) => onChange(v === null ? noTag : Number(v))}
        invalid={errors !== undefined}
        describedBy={errors !== undefined ? `${id}-problem` : undefined}
        groups={[
          { id: "", options: tags.map((x) => ({ id: String(x.id), name: x.name, marker })) },
        ]}
        status={listStatus(query)}
        nameOf={nameOf}
        markerOf={() => marker}
        addLabel={t("autoresp.tag")}
        searchLabel={t("autoresp.searchTags")}
      />
      {value === noTag && data !== undefined && data.state !== TagStateReady && (
        <p className="text-muted-foreground text-xs">{tagLabel({ name: "", state: data.state })}</p>
      )}
    </Labelled>
  );
}
