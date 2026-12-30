import {
  type Row,
  type Status,
  StatusDraft,
  StatusEnded,
  StatusGone,
  StatusNotConfirmed,
  StatusRemoving,
  StatusUp,
} from "@/api/gen/updates";
import { type MessageId, t } from "@/app/strings";
import { Badge } from "@/components/ui/badge";

const labels: Readonly<Record<Status, MessageId>> = {
  [StatusDraft]: "updates.draft",
  [StatusUp]: "updates.up",
  [StatusNotConfirmed]: "updates.notConfirmed",
  [StatusGone]: "updates.gone",
  [StatusRemoving]: "updates.removing",
  [StatusEnded]: "updates.ended",
};

/** The statuses that need someone. */
const amiss: readonly Status[] = [StatusNotConfirmed, StatusGone];

/** The statuses a list's tab says already. */
const plain: readonly Status[] = [StatusDraft, StatusUp, StatusEnded];

/** An update's status, unless the list it is `listed` in says it, and what its post still waits for. */
export function Marks({
  update: { status, unpublished, outdated },
  listed = false,
}: {
  readonly update: Pick<Row, "status" | "unpublished" | "outdated">;
  readonly listed?: boolean;
}) {
  return (
    <>
      {!(listed && plain.includes(status)) && (
        <Badge variant={amiss.includes(status) ? "destructive" : "secondary"}>
          {t(labels[status])}
        </Badge>
      )}
      {unpublished && <Badge variant="outline">{t("updates.unpublished")}</Badge>}
      {outdated && <Badge variant="outline">{t("updates.outdated")}</Badge>}
    </>
  );
}
