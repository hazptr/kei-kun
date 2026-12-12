import { Bot } from "lucide-react";
import { cn } from "@/lib/utils";

/** The bot's mark: a robot on an indigo-violet tile. */
export function BrandMark({ className }: { readonly className?: string }) {
  return (
    <div
      aria-hidden
      className={cn(
        "flex shrink-0 items-center justify-center rounded-lg bg-linear-to-br from-indigo-500 to-violet-500 text-white",
        className,
      )}
    >
      <Bot className="size-1/2" />
    </div>
  );
}
