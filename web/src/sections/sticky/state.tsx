import {
  type Post,
  type State,
  StateFailed,
  StateNoChannel,
  StatePosted,
  StateRetrying,
} from "@/api/gen/sticky";
import { t } from "@/app/strings";
import { Badge } from "@/components/ui/badge";

const variants: Partial<Record<State, "destructive" | "default" | "outline">> = {
  [StateFailed]: "destructive",
  [StateNoChannel]: "destructive",
  [StateRetrying]: "outline",
  [StatePosted]: "default",
};

/** What the bot is doing with a sticky. */
export function StateBadge({ state }: { readonly state: State }) {
  return <Badge variant={variants[state] ?? "secondary"}>{t(`sticky.state.${state}`)}</Badge>;
}

/** Why a sticky isn't posted, in the server's words; nothing when it is. */
export function PostProblem({ post }: { readonly post: Post }) {
  return post.problem === "" ? null : (
    <p className="break-words text-destructive text-sm">{post.problem}</p>
  );
}
