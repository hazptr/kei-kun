import { useId, useState } from "react";
import { Switch } from "@/components/ui/switch";
import { t } from "./strings";

const storage = "kei-kun.settings.showKeys";

/** Show setting IDs, on settings pages and Access alike; kept in the browser when it allows storage. */
export function useShowKeys(): [boolean, (v: boolean) => void] {
  const [show, setShow] = useState(() => {
    try {
      return window.localStorage.getItem(storage) === "1";
    } catch {
      return false;
    }
  });
  return [
    show,
    (v) => {
      setShow(v);
      try {
        window.localStorage.setItem(storage, v ? "1" : "0");
      } catch {
        // Storage refused (private mode, quota): the choice lasts for this page.
      }
    },
  ];
}

export function ShowKeysSwitch({
  show,
  onChange,
}: {
  readonly show: boolean;
  readonly onChange: (v: boolean) => void;
}) {
  const id = useId();
  return (
    <span className="flex items-center gap-2">
      <Switch id={id} checked={show} onCheckedChange={onChange} />
      <label htmlFor={id} className="text-muted-foreground text-sm">
        {t("settings.showKeys")}
      </label>
    </span>
  );
}
