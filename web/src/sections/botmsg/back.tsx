import { BackLink } from "@/app/record";
import { t } from "@/app/strings";
import { listPath } from "./model";

/** The link back to the sent messages. */
export function Back() {
  return <BackLink to={listPath} label={t("botmsg.title")} />;
}
