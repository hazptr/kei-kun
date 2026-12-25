import { BackLink } from "@/app/record";
import { t } from "@/app/strings";
import { listPath } from "./model";

/** The link back to the tag list. */
export function Back() {
  return <BackLink to={listPath} label={t("tags.title")} />;
}
