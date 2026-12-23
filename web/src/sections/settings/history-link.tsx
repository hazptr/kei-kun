import { History } from "lucide-react";
import { Link } from "react-router";
import type { Group } from "@/api/gen/settingsapi";
import { t } from "@/app/strings";
import { Button } from "@/components/ui/button";
import { historyPage } from "./model";

/** Opens the settings history of a group, on its page. */
export function HistoryLink({ group }: { readonly group: Group }) {
  return (
    <Button asChild variant="outline" size="sm">
      <Link
        to={historyPage(group.name)}
        aria-label={t("settings.historyOf", { group: group.title })}
      >
        <History aria-hidden />
        {t("settings.history")}
      </Link>
    </Button>
  );
}
