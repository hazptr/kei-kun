import { Component, createRef, type ReactNode, type RefObject } from "react";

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
    // The browser's own scroll anchoring would move the page for the same change.
    root.style.setProperty("overflow-anchor", "none");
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
    const moved = mark === undefined ? 0 : mark.el.getBoundingClientRect().top - mark.top;
    if (moved !== 0) {
      window.scrollBy(0, moved);
    }
    this.root.current?.style.removeProperty("overflow-anchor");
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
