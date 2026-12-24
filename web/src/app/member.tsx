import { ShieldCheck } from "lucide-react";
import { Component, type ReactNode, useContext, useId, useState } from "react";
import { Link, useParams } from "react-router";
import { Button } from "@/components/ui/button";
import { useIsMobile } from "@/hooks/use-mobile";
import { cn } from "@/lib/utils";
import { CapUse } from "./access-model";
import { modeOff } from "./features";
import { isId } from "./list";
import { DeleteData } from "./member-data";
import { PersonName } from "./people";
import {
  type MemberPanel,
  type MemberPanelPlace,
  SectionsContext,
  visibleSections,
} from "./sections";
import { useSession } from "./session";
import { ErrorState } from "./states";
import { t } from "./strings";

// The member page (ADR 0013 §8): one person's history, members and people who left alike, built
// from the panels of the sections the viewer has (each section's `memberPanels`). Each panel loads
// and fails on its own.

/** A panel with the section it comes from. */
interface Placed {
  readonly section: string;
  readonly panel: MemberPanel;
}

const defaultOrder = 100;

/**
 * The panels of the sections /api/me lists for the viewer, but for those that need their feature
 * running while it is Off, by place, then order, then section;
 * and whether the viewer has a section.
 */
function usePanels(): [Record<MemberPanelPlace, Placed[]>, (name: string) => boolean] {
  const { me } = useSession();
  const bundled = useContext(SectionsContext);
  const out: Record<MemberPanelPlace, Placed[]> = {
    header: [],
    actions: [],
    side: [],
    main: [],
  };
  const visible = visibleSections(me);
  for (const s of visible) {
    const local = bundled.find((b) => b.name === s.name);
    const off = me.features.find((f) => f.name === s.name)?.mode === modeOff;
    for (const panel of local?.memberPanels ?? []) {
      const there = panel.running !== true || !off;
      if (there && (panel.cap === undefined || me.caps.includes(panel.cap))) {
        out[panel.place ?? "main"].push({ section: s.name, panel });
      }
    }
  }
  for (const list of Object.values(out)) {
    list.sort(
      (a, b) =>
        (a.panel.order ?? defaultOrder) - (b.panel.order ?? defaultOrder) ||
        a.section.localeCompare(b.section),
    );
  }
  return [out, (name) => visible.some((s) => s.name === name)];
}

/** /members/<id>: the header panels on top, then the rest in two columns, or tabs on phones. */
export function MemberPage() {
  const { id = "" } = useParams();
  const [panels, hasSection] = usePanels();
  const { me } = useSession();
  if (!isId(id)) {
    return <h1 className="font-semibold text-2xl">{t("state.notFound")}</h1>;
  }
  return (
    // Keyed by the person, so opening another resets each panel (its tab, its loaded pages).
    <div key={id} className="mx-auto flex w-full max-w-6xl flex-col gap-6">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-start">
        <div className="flex min-w-0 flex-1 flex-col gap-6">
          {panels.header.length === 0 ? (
            <h1 className="font-semibold text-2xl">
              <PersonName id={id} person={undefined} />
            </h1>
          ) : (
            panels.header.map((p) => (
              <Frame key={p.panel.id} placed={p} userId={id} hasSection={hasSection} bare />
            ))
          )}
        </div>
        <div className="flex flex-wrap items-start gap-2">
          {panels.actions.map((p) => (
            <Frame key={p.panel.id} placed={p} userId={id} hasSection={hasSection} bare />
          ))}
          {me.caps.includes(CapUse) && (
            <Button asChild variant="outline" size="sm">
              <Link to={`/access?check=${id}`}>
                <ShieldCheck aria-hidden />
                {t("access.check")}
              </Link>
            </Button>
          )}
          <DeleteData userId={id} />
        </div>
      </div>
      <Panels columns={[panels.side, panels.main]} userId={id} hasSection={hasSection} />
    </div>
  );
}

/**
 * The panels in two columns; on phones a tab per panel, only the selected one mounted. A panel stays
 * mounted when a turned phone changes one into the other, its open dialog with it: the elements are
 * the same, and the tab selected then is the panel used last.
 */
function Panels({
  columns,
  userId,
  hasSection,
}: {
  readonly columns: readonly Placed[][];
  readonly userId: string;
  readonly hasSection: (name: string) => boolean;
}) {
  const isMobile = useIsMobile();
  const panels = columns.flat();
  const [selected, setSelected] = useState(panels[0]?.panel.id ?? "");
  const base = useId();
  const current = panels.find((p) => p.panel.id === selected) ?? panels[0];
  if (current === undefined) {
    return null;
  }
  return (
    <div className="flex flex-col gap-4">
      {isMobile && (
        <PanelTabs panels={panels} current={current} base={base} onSelect={setSelected} />
      )}
      <div
        {...(isMobile && {
          id: `${base}-panel`,
          role: "tabpanel",
          "aria-labelledby": `${base}-tab-${current.panel.id}`,
        })}
        className={cn(
          "min-w-0",
          !isMobile &&
            "grid grid-cols-1 items-start gap-6 lg:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]",
        )}
      >
        {columns.map((column, i) => (
          <div
            // biome-ignore lint/suspicious/noArrayIndexKey: the two columns never move
            key={i}
            className={cn("min-w-0", !isMobile && "flex flex-col gap-6")}
          >
            {column
              .filter((p) => !isMobile || p === current)
              .map((p) => (
                <Frame
                  key={p.panel.id}
                  placed={p}
                  userId={userId}
                  hasSection={hasSection}
                  bare={isMobile}
                  onUse={() => setSelected(p.panel.id)}
                />
              ))}
          </div>
        ))}
      </div>
    </div>
  );
}

/** The tabs of a phone's panels. */
function PanelTabs({
  panels,
  current,
  base,
  onSelect,
}: {
  readonly panels: readonly Placed[];
  readonly current: Placed;
  /** What the tabs' and the panel's element IDs start with. */
  readonly base: string;
  readonly onSelect: (id: string) => void;
}) {
  const move = (to: number) => {
    const next = panels[(to + panels.length) % panels.length];
    if (next !== undefined) {
      onSelect(next.panel.id);
      document.getElementById(`${base}-tab-${next.panel.id}`)?.focus();
    }
  };
  return (
    <div
      role="tablist"
      aria-label={t("member.panels")}
      className="-mx-4 flex gap-1 overflow-x-auto border-b px-4"
    >
      {panels.map((p, i) => {
        const on = p.panel.id === current.panel.id;
        return (
          <button
            key={p.panel.id}
            id={`${base}-tab-${p.panel.id}`}
            type="button"
            role="tab"
            aria-selected={on}
            aria-controls={`${base}-panel`}
            tabIndex={on ? 0 : -1}
            onClick={() => onSelect(p.panel.id)}
            onKeyDown={(e) => {
              const keys: Record<string, number> = {
                ArrowRight: i + 1,
                ArrowLeft: i - 1,
                Home: 0,
                End: panels.length - 1,
              };
              const to = keys[e.key];
              if (to !== undefined) {
                e.preventDefault();
                move(to);
              }
            }}
            className={cn(
              "-mb-px min-h-10 pointer-coarse:min-h-11 shrink-0 whitespace-nowrap border-b-2 px-3 font-medium text-sm",
              on
                ? "border-foreground text-foreground"
                : "border-transparent text-muted-foreground hover:text-foreground",
            )}
          >
            {t(p.panel.title)}
          </button>
        );
      })}
    </div>
  );
}

interface FrameProps {
  readonly placed: Placed;
  readonly userId: string;
  readonly hasSection: (name: string) => boolean;
  /** Without the card and heading: the header, and a panel under its tab. */
  readonly bare?: boolean;
  /** Told when the focus enters the panel or a dialog of it. */
  readonly onUse?: () => void;
}

/** One panel: its heading and card, and a boundary so a panel that throws fails alone. */
function Frame({ placed: { panel }, userId, hasSection, bare = false, onUse }: FrameProps) {
  const { me } = useSession();
  const Panel = panel.component;
  const headingId = useId();
  return (
    // biome-ignore lint/a11y/noStaticElementInteractions: it only notes the use; the controls inside handle it
    <section
      {...(bare ? { "aria-label": t(panel.title) } : { "aria-labelledby": headingId })}
      className="flex min-w-0 flex-col gap-3"
      onFocus={onUse}
    >
      {!bare && (
        <h2 id={headingId} className="font-semibold text-lg">
          {t(panel.title)}
        </h2>
      )}
      <PanelBoundary>
        <Panel userId={userId} hasSection={hasSection} can={(cap) => me.caps.includes(cap)} />
      </PanelBoundary>
    </section>
  );
}

interface BoundaryState {
  readonly error: unknown;
  readonly failed: boolean;
}

/** A panel's error boundary: its failure in place of it, with Retry rendering it again. */
class PanelBoundary extends Component<{ readonly children: ReactNode }, BoundaryState> {
  override state: BoundaryState = { error: undefined, failed: false };

  static getDerivedStateFromError(error: unknown): BoundaryState {
    return { error, failed: true };
  }

  override render() {
    if (!this.state.failed) {
      return this.props.children;
    }
    return (
      <ErrorState
        title={t("member.panelFailed")}
        error={this.state.error}
        onRetry={() => this.setState({ error: undefined, failed: false })}
      />
    );
  }
}
