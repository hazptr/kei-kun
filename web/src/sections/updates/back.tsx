import type { Status } from "@/api/gen/updates";
import { BackLink } from "@/app/record";
import { t } from "@/app/strings";
import { listOf } from "./model";

/** The link back to the updates, on the list with those of `status`. */
export function Back({ status = "up" }: { readonly status?: Status }) {
  return <BackLink to={listOf(status)} label={t("updates.title")} />;
}
