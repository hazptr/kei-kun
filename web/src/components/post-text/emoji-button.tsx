import { type ReactElement, useRef, useState } from "react";
import { t } from "@/app/strings";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Sheet, SheetContent, SheetTitle, SheetTrigger } from "@/components/ui/sheet";
import { useIsMobile } from "@/hooks/use-mobile";
import { EmojiPicker } from "./emoji-picker";
import { useKeyboardInset } from "./keyboard-inset";

/** `children`, a button, opening the emoji picker: over the page, or as a sheet on a narrow
 * screen and for fingers. What is picked goes to `onPick` once the picker let go of the focus. */
export function EmojiButton({
  withServer,
  onPick,
  children,
}: {
  readonly withServer: boolean;
  readonly onPick: (text: string) => void;
  readonly children: ReactElement<{ "aria-label"?: string }>;
}) {
  const [open, setOpen] = useState(false);
  const narrow = useIsMobile();
  const phone = narrow || window.matchMedia("(pointer: coarse)").matches;
  const keyboard = useKeyboardInset(open && phone);
  const picked = useRef<string | null>(null);
  const picker = (
    <EmojiPicker
      withServer={withServer}
      phone={phone}
      onPick={(text) => {
        picked.current = text;
        setOpen(false);
      }}
    />
  );
  const onCloseAutoFocus = (e: Event) => {
    if (picked.current !== null) {
      e.preventDefault(); // the field takes it
      onPick(picked.current);
      picked.current = null;
    }
  };
  if (phone) {
    return (
      <Sheet open={open} onOpenChange={setOpen}>
        <SheetTrigger asChild aria-label={t("post.emoji")}>
          {children}
        </SheetTrigger>
        <SheetContent
          side="bottom"
          aria-describedby={undefined}
          showCloseButton={false}
          className="max-h-[80svh] gap-0 rounded-t-xl p-3"
          style={keyboard === 0 ? undefined : { bottom: keyboard }}
          onOpenAutoFocus={(e) => {
            // Not the search: the keyboard would cover the grid.
            e.preventDefault();
            (e.currentTarget as HTMLElement).focus();
          }}
          onCloseAutoFocus={onCloseAutoFocus}
        >
          <SheetTitle className="sr-only">{t("post.emoji")}</SheetTitle>
          {picker}
        </SheetContent>
      </Sheet>
    );
  }
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild aria-label={t("post.emoji")}>
        {children}
      </PopoverTrigger>
      <PopoverContent
        align="end"
        collisionPadding={8}
        aria-label={t("post.emoji")}
        className="max-h-(--radix-popover-content-available-height) w-88 gap-0 p-2"
        onCloseAutoFocus={onCloseAutoFocus}
      >
        {picker}
      </PopoverContent>
    </Popover>
  );
}
