import {
  Component,
  createRef,
  type ReactNode,
  type RefObject,
  type SyntheticEvent,
  useLayoutEffect,
  useRef,
} from "react";

interface SteadyProps {
  /** Takes the focus when what held it is gone. */
  readonly home: RefObject<HTMLElement | null>;
  readonly className?: string;
  readonly children: ReactNode;
}

/** An element and where it was on screen before an update. */
interface Mark {
  readonly el: Element;
  readonly top: number;
}

/** What someone was at before an update: what had the focus, and what to keep in place, the first of
 * `marks` that is still there. */
interface Place {
  readonly focused: HTMLElement | null;
  readonly marks: readonly Mark[];
}

function inView(el: Element): boolean {
  const { top, bottom } = el.getBoundingClientRect();
  return bottom > 0 && top < window.innerHeight;
}

/** Scrolls so that the mark is where it was, after an update of root's content and before it is painted;
 * gives how far it still is, where the page is too short. */
function putBack(root: HTMLElement, { el, top }: Mark): number {
  const moved = () => el.getBoundingClientRect().top - top;
  // The browser's own scroll anchoring would move the page for the same change.
  root.style.setProperty("overflow-anchor", "none");
  const by = moved();
  if (by !== 0) {
    window.scrollBy(0, by);
  }
  const rest = by === 0 ? 0 : moved();
  root.style.removeProperty("overflow-anchor");
  return rest;
}

/** Keeps the control just used in a form where it is on screen while what is over and under it comes
 * and goes. Where the page gets too short for that, the form keeps the room until the next one.
 * Gives the form's handler for a click or a change, before the control's own. */
export function useSteadyControl(
  formRef: RefObject<HTMLFormElement | null>,
): (e: SyntheticEvent) => void {
  const used = useRef<Mark | null>(null);
  useLayoutEffect(() => {
    const form = formRef.current;
    const mark = used.current;
    if (form === null || mark?.el.isConnected !== true) {
      return;
    }
    form.style.removeProperty("min-height");
    const short = putBack(form, mark);
    if (short > 0) {
      form.style.setProperty("min-height", `${form.offsetHeight + short}px`);
      putBack(form, mark);
    }
  });
  return ({ target }) => {
    if (target instanceof Element) {
      const mark = { el: target, top: target.getBoundingClientRect().top };
      used.current = mark;
      // What renders later isn't its doing.
      requestAnimationFrame(() => {
        if (used.current === mark) {
          used.current = null;
        }
      });
    }
  };
}

/** The element the selected text starts in, if it is inside root. */
function selected(root: Element): Element | null {
  const sel = window.getSelection();
  const el = sel?.isCollapsed === false ? sel.anchorNode?.parentElement : null;
  return el != null && root.contains(el) ? el : null;
}

/**
 * A page that changes by itself and keeps what someone reads where it is on screen: the focused
 * element or the selected text, else, once scrolled, the first line in view. At the top with neither, what
 * comes in on top pushes the rest down: it is the news. The focus stays on its element, or goes to
 * `home` once that is gone.
 */
export class Steady extends Component<SteadyProps> {
  private readonly root = createRef<HTMLDivElement>();

  override getSnapshotBeforeUpdate(): Place | null {
    const root = this.root.current;
    if (root === null) {
      return null;
    }
    const active = document.activeElement;
    const focused = active instanceof HTMLElement && root.contains(active) ? active : null;
    const held = [focused, selected(root)].filter((el) => el !== null && inView(el));
    const marks = [...held, ...(window.scrollY > 0 ? linesInView(root) : [])].flatMap((el) =>
      el === null ? [] : [{ el, top: el.getBoundingClientRect().top }],
    );
    return { focused, marks };
  }

  override componentDidUpdate(_props: SteadyProps, _state: object, place: Place | null): void {
    if (place === null) {
      return;
    }
    const { focused, marks } = place;
    if (focused !== null && document.activeElement !== focused) {
      const to = focused.isConnected ? focused : this.props.home.current;
      to?.focus({ preventScroll: true });
    }
    const mark = marks.find(({ el }) => el.isConnected);
    const root = this.root.current;
    if (root !== null && mark !== undefined) {
      putBack(root, mark);
    }
  }

  override render() {
    return (
      <div ref={this.root} className={this.props.className}>
        {this.props.children}
      </div>
    );
  }
}

/** The rows and detail lines that start in view, from the top. */
function linesInView(root: Element): Element[] {
  return [...root.querySelectorAll("li, dl > div")].filter(
    (el) => inView(el) && el.getBoundingClientRect().top >= 0,
  );
}
