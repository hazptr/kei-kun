import {
  ClipboardList,
  Ghost,
  LayoutDashboard,
  LogOut,
  Monitor,
  Moon,
  Puzzle,
  RefreshCw,
  Search,
  ShieldCheck,
  SlidersHorizontal,
  Sun,
  XIcon,
} from "lucide-react";
import { type ReactNode, useEffect, useId, useState } from "react";
import { NavLink, Outlet, useLocation, useNavigate } from "react-router";
import type { MeUser } from "@/api/gen/dashboard";
import { Alert, AlertAction, AlertTitle } from "@/components/ui/alert";
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { SheetClose } from "@/components/ui/sheet";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupContent,
  SidebarHeader,
  SidebarInset,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarProvider,
  SidebarTrigger,
  useSidebar,
} from "@/components/ui/sidebar";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { cn } from "@/lib/utils";
import { CapUse } from "./access-model";
import { avatarUrl } from "./avatar";
import { BotAvatar, useBrand } from "./brand";
import {
  hasSection,
  modeOff,
  modeOn,
  modeShadow,
  settingsTab,
  shadowLogTab,
  useFeaturePages,
} from "./features";
import { modeLabel } from "./health";
import { useModules, Waiting } from "./modes";
import { MemberSearch, memberPath } from "./people";
import { useSession } from "./session";
import { errorText } from "./states";
import { type MessageId, t } from "./strings";
import { type Theme, themes, useTheme } from "./theme";

/** The signed-in layout: sidebar (a sheet on phones), a header with the page title, the page. */
export function Shell() {
  return (
    <SidebarProvider>
      <AppSidebar />
      <SidebarInset>
        <header className="flex h-14 shrink-0 items-center gap-2 border-b px-4">
          <SidebarTrigger />
          <BotAvatar className="size-6 text-xs md:hidden" />
          <PageTitle />
          <HeaderSearch />
        </header>
        <div className="flex-1 p-4 md:p-8">
          <NewVersion />
          <Outlet />
        </div>
      </SidebarInset>
    </SidebarProvider>
  );
}

/** The app changed on the server since this tab loaded it. It reloads only when asked to: a form may
 * hold edits. */
function NewVersion() {
  const { outdated } = useSession();
  if (!outdated) {
    return null;
  }
  return (
    <Alert role="status" className="mx-auto mb-6 max-w-6xl">
      <RefreshCw aria-hidden />
      <AlertTitle>{t("shell.newVersion")}</AlertTitle>
      <AlertAction className="top-1/2 -translate-y-1/2">
        <Button variant="outline" size="sm" onClick={() => window.location.reload()}>
          {t("state.reload")}
        </Button>
      </AlertAction>
    </Alert>
  );
}

function PageTitle() {
  const { me } = useSession();
  const { pathname } = useLocation();
  let title = "";
  if (pathname === "/") {
    title = t("shell.overview");
  } else if (pathname === "/audit" || pathname.startsWith("/audit/")) {
    title = t("audit.title");
  } else if (pathname.startsWith("/members/")) {
    title = t("member.title");
  } else if (pathname === "/access") {
    title = t("access.title");
  } else {
    const name = /^\/m\/([^/]+)/.exec(pathname)?.[1];
    title =
      name === settingsTab
        ? t("shell.general")
        : (me.features.find((f) => f.name === name)?.title ??
          me.sections.find((s) => s.name === name)?.title ??
          "");
  }
  return <span className="min-w-0 flex-1 truncate font-medium text-sm">{title}</span>;
}

/** Whether a key press belongs to a field (typing there), not to the page. */
function typing(target: EventTarget | null): boolean {
  return (
    target instanceof HTMLElement &&
    (target.isContentEditable || ["INPUT", "TEXTAREA", "SELECT"].includes(target.tagName))
  );
}

/**
 * The header's member search (ADR 0013 §14): people in the server or not, through the member
 * search; picking one opens their member page. "/" opens it from anywhere but a field.
 */
function HeaderSearch() {
  const [open, setOpen] = useState(false);
  const navigate = useNavigate();
  const listboxId = useId();
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "/" && !e.ctrlKey && !e.metaKey && !e.altKey && !typing(e.target)) {
        e.preventDefault();
        setOpen(true);
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button
          variant="outline"
          size="sm"
          className="text-muted-foreground"
          aria-label={t("member.find")}
          aria-keyshortcuts={t("member.findShortcut")}
        >
          <Search aria-hidden />
          <span className="hidden sm:inline">{t("member.find")}</span>
          <kbd className="hidden rounded border px-1 font-mono text-xs md:inline">
            {t("member.findShortcut")}
          </kbd>
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-72 p-2">
        <MemberSearch
          listboxId={listboxId}
          selected={[]}
          full={false}
          max={0}
          multi={false}
          onPick={(p) => {
            setOpen(false);
            void navigate(memberPath(p.id));
          }}
        />
      </PopoverContent>
    </Popover>
  );
}

function AppSidebar() {
  const { me } = useSession();
  const pages = useFeaturePages();
  const modules = useModules().data?.features;
  const { isMobile, setOpenMobile } = useSidebar();
  const { name } = useBrand();
  const close = () => {
    if (isMobile) {
      setOpenMobile(false);
    }
  };
  return (
    <Sidebar>
      <SidebarHeader>
        <div className="flex items-center gap-3 p-2">
          <BotAvatar className="size-8" />
          <span className="flex-1 truncate font-semibold">{name}</span>
          {isMobile && (
            <SheetClose asChild>
              <Button variant="ghost" size="icon-sm" aria-label={t("shell.close")}>
                <XIcon aria-hidden />
              </Button>
            </SheetClose>
          )}
        </div>
      </SidebarHeader>
      <SidebarContent>
        <nav aria-label={t("shell.navigation")}>
          <NavGroup>
            <NavItem to="/" end label={t("shell.overview")} onNavigate={close}>
              <LayoutDashboard aria-hidden />
            </NavItem>
          </NavGroup>
          <NavGroup>
            {pages.map(({ feature, section }) => {
              const Icon = section.icon ?? Puzzle;
              return (
                <NavItem
                  key={feature.name}
                  to={`/m/${feature.name}`}
                  label={feature.title}
                  mode={feature.mode}
                  next={modules?.find((m) => m.name === feature.name)?.stored}
                  onNavigate={close}
                >
                  <Icon aria-hidden />
                </NavItem>
              );
            })}
          </NavGroup>
          <NavGroup>
            {hasSection(me, settingsTab) && (
              <NavItem to="/m/settings" label={t("shell.general")} onNavigate={close}>
                <SlidersHorizontal aria-hidden />
              </NavItem>
            )}
            {me.caps.includes(CapUse) && (
              <NavItem to="/access" label={t("access.title")} onNavigate={close}>
                <ShieldCheck aria-hidden />
              </NavItem>
            )}
            {hasSection(me, shadowLogTab) && (
              <NavItem to="/m/shadowlog" label={t("shadowlog.title")} onNavigate={close}>
                <Ghost aria-hidden />
              </NavItem>
            )}
            <NavItem to="/audit" label={t("audit.title")} onNavigate={close}>
              <ClipboardList aria-hidden />
            </NavItem>
          </NavGroup>
        </nav>
        {/* On phones the whole menu scrolls: under a fixed footer the last entries were hidden. */}
        {isMobile && <UserFooter user={me.user} onAsked={close} />}
      </SidebarContent>
      {!isMobile && (
        <SidebarFooter>
          <UserFooter user={me.user} onAsked={close} />
        </SidebarFooter>
      )}
    </Sidebar>
  );
}

function NavGroup({ children }: { readonly children: ReactNode }) {
  return (
    <SidebarGroup className="border-b py-2 last:border-b-0">
      <SidebarGroupContent>
        <SidebarMenu className="gap-0.5">{children}</SidebarMenu>
      </SidebarGroupContent>
    </SidebarGroup>
  );
}

interface NavItemProps {
  readonly to: string;
  readonly label: string;
  readonly end?: boolean;
  readonly onNavigate: () => void;
  /** A feature's mode: said unless it is On. */
  readonly mode?: string;
  /** The mode saved for it, once known: what a restart brings. */
  readonly next?: string | undefined;
  readonly children: ReactNode;
}

function NavItem({ to, label, end, onNavigate, mode = modeOn, next, children }: NavItemProps) {
  const { pathname } = useLocation();
  const active = end === true ? pathname === to : pathname === to || pathname.startsWith(`${to}/`);
  const waiting = next !== undefined && next !== mode;
  return (
    <SidebarMenuItem>
      <SidebarMenuButton asChild isActive={active}>
        <NavLink to={to} end={end === true} onClick={onNavigate}>
          {children}
          <span className={cn("min-w-0 truncate", mode === modeOff && "text-muted-foreground")}>
            {label}
          </span>
          {(mode !== modeOn || waiting) && (
            <span className="ml-auto flex shrink-0 items-center gap-1.5 text-xs">
              <span
                className={
                  mode === modeShadow
                    ? "text-amber-700 dark:text-amber-400"
                    : "text-muted-foreground"
                }
              >
                {modeLabel(mode)}
              </span>
              {waiting && <Waiting mode={next} />}
            </span>
          )}
        </NavLink>
      </SidebarMenuButton>
    </SidebarMenuItem>
  );
}

const themeLabels: Readonly<Record<Theme, MessageId>> = {
  dark: "shell.theme.dark",
  light: "shell.theme.light",
  system: "shell.theme.system",
};
const themeIcons: Readonly<Record<Theme, typeof Moon>> = {
  dark: Moon,
  light: Sun,
  system: Monitor,
};

interface UserFooterProps {
  readonly user: MeUser;
  /** The page asks something before signing out. */
  readonly onAsked: () => void;
}

function UserFooter({ user, onAsked }: UserFooterProps) {
  const { signOut, signingOut, signOutError } = useSession();
  const { theme, setTheme } = useTheme();
  const src = avatarUrl(user);
  return (
    <div className="flex flex-col gap-3 p-2">
      <div className="flex items-center gap-3">
        <Avatar>
          {src !== "" && <AvatarImage src={src} alt="" />}
          <AvatarFallback>{user.name.slice(0, 1).toUpperCase()}</AvatarFallback>
        </Avatar>
        <span className="truncate font-medium text-sm">{user.name}</span>
        {user.admin && <Badge variant="secondary">{t("shell.admin")}</Badge>}
      </div>
      <ToggleGroup
        type="single"
        variant="outline"
        size="sm"
        spacing={0}
        aria-label={t("shell.theme")}
        value={theme}
        onValueChange={(v) => {
          const picked = themes.find((x) => x === v);
          if (picked !== undefined) {
            setTheme(picked);
          }
        }}
        className="w-full"
      >
        {themes.map((th) => {
          const Icon = themeIcons[th];
          return (
            <ToggleGroupItem key={th} value={th} className="flex-1">
              <Icon aria-hidden />
              {t(themeLabels[th])}
            </ToggleGroupItem>
          );
        })}
      </ToggleGroup>
      <Button
        variant="ghost"
        size="sm"
        className="justify-start"
        disabled={signingOut}
        onClick={() => {
          if (signOut()) {
            onAsked();
          }
        }}
      >
        <LogOut aria-hidden />
        {t("shell.signOut")}
      </Button>
      {signOutError !== null && signOutError !== undefined && (
        <p role="alert" className="text-destructive text-xs">
          {t("shell.signOutFailed", { error: errorText(signOutError) })}
        </p>
      )}
    </div>
  );
}
