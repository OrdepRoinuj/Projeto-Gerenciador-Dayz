import { memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, NavLink, Outlet, useLocation, useNavigate } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { ApiError, api, getHealth, type ServiceStatus } from "../api";
import { useAuth } from "../auth";
import { atLeast } from "../roles";
import { locate, screenPath, visibleAreas, type Area } from "../nav";
import { useContentSlug } from "../contentSlug";
import { useLiveEvents } from "../live";
import { Icon } from "./Icon";
import { BrandLogo } from "./BrandLogo";
import { AreaSwitcher } from "./AreaSwitcher";
import { BRAND_SIGNATURE, resolveDisplayVersion } from "../version";

export type DaemonHealthState = "loading" | "ok" | "restricted" | "unreachable";

function isHealthAuthError(err: unknown): err is ApiError {
  return err instanceof ApiError && (err.status === 401 || err.status === 403);
}

function isHealthUnavailableError(err: unknown): boolean {
  if (!err || isHealthAuthError(err)) return false;
  if (err instanceof ApiError) return err.status >= 500;
  return true;
}

export interface SidebarProps {
  areas: Area[];
  current: Area | undefined;
  slug: string;
  instanceIds: string[];
  onSelectArea: (area: Area) => void;
  onChangeSlug: (slug: string) => void;
  version?: string;
  healthState: DaemonHealthState;
  live: boolean;
  isAdmin: boolean;
  userName?: string;
  onLogout: () => void;
  drawerOpen?: boolean;
  onCloseDrawer?: () => void;
}

interface MobileTopbarProps {
  drawerOpen: boolean;
  onToggleDrawer: () => void;
  version?: string;
  healthState: DaemonHealthState;
  live: boolean;
}

const MobileTopbar = memo(function MobileTopbar({
  drawerOpen,
  onToggleDrawer,
  version,
  healthState,
  live,
}: MobileTopbarProps) {
  const dotClass =
    healthState === "ok"
      ? "dot ok"
      : healthState === "restricted"
        ? "dot warn"
        : healthState === "loading"
          ? "dot"
          : "dot bad";

  const statusLabel =
    healthState === "ok"
      ? live
        ? "ao vivo"
        : "online"
      : healthState === "restricted"
        ? "restrito"
        : healthState === "loading"
          ? "conectando"
          : "offline";

  return (
    <header className="mobile-topbar">
      <button
        type="button"
        className="mobile-menu-btn"
        aria-label={drawerOpen ? "Fechar menu" : "Abrir menu"}
        aria-expanded={drawerOpen}
        aria-controls="mobile-nav-drawer"
        onClick={onToggleDrawer}
      >
        <svg width={22} height={22} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
          <path d={drawerOpen ? "M6 6l12 12M18 6L6 18" : "M4 7h16M4 12h16M4 17h16"} />
        </svg>
      </button>
      <BrandLogo version={version} compact />
      <span className="mobile-topbar-status mono small" title={`ordd · ${statusLabel}`}>
        <span className={dotClass} />
        {statusLabel}
      </span>
    </header>
  );
});

export const Sidebar = memo(function Sidebar({
  areas,
  current,
  slug,
  instanceIds,
  onSelectArea,
  onChangeSlug,
  version,
  healthState,
  live,
  isAdmin,
  userName,
  onLogout,
  drawerOpen = false,
  onCloseDrawer,
}: SidebarProps) {
  const statusText =
    healthState === "ok"
      ? live
        ? "ordd · ao vivo"
        : "ordd · online"
      : healthState === "restricted"
        ? "ordd · acesso restrito"
        : healthState === "loading"
          ? "ordd · conectando…"
          : "ordd · sem resposta";

  const dotClass =
    healthState === "ok"
      ? "dot ok"
      : healthState === "restricted"
        ? "dot warn"
        : healthState === "loading"
          ? "dot"
          : "dot bad";

  return (
    <aside id="mobile-nav-drawer" className={drawerOpen ? "sidebar drawer-open" : "sidebar"}>
      <div className="side-top">
        <div className="side-brand-row">
          <BrandLogo version={version} />
          {onCloseDrawer && (
            <button
              type="button"
              className="drawer-close-btn"
              aria-label="Fechar menu de navegação"
              onClick={onCloseDrawer}
            >
              <Icon name="close" size={20} />
            </button>
          )}
        </div>
        <AreaSwitcher areas={areas} currentArea={current?.id ?? "ops"} onSelectArea={onSelectArea} />
      </div>

      {current?.perInstance && (
        <label className="side-picker">
          <span>Instância</span>
          <select value={slug} onChange={(e) => onChangeSlug(e.target.value)} aria-label="Instância do editor">
            {instanceIds.map((id) => (
              <option key={id} value={id}>
                {id}
              </option>
            ))}
          </select>
        </label>
      )}

      <nav className="side-nav" aria-label="Navegação principal">
        {current?.screens.map((s) => (
          <NavLink key={s.id} to={screenPath(s, slug)} onClick={onCloseDrawer}>
            <Icon name={s.icon} />
            {s.label}
          </NavLink>
        ))}
      </nav>

      <div className="side-footer">
        {isAdmin ? (
          <NavLink to="/ops/services" className="daemon daemon-link" title="Gerenciar serviços do daemon" onClick={onCloseDrawer}>
            <span className={dotClass} />
            <strong className="mono small">{statusText}</strong>
          </NavLink>
        ) : (
          <div className="daemon">
            <span className={dotClass} />
            <strong className="mono small">{statusText}</strong>
          </div>
        )}
        <div className="user-row">
          <NavLink to="/ops/account" className="mono small account-link" title="Minha conta" onClick={onCloseDrawer}>
            {userName}
          </NavLink>
          <button type="button" className="link-btn" onClick={onLogout}>
            <Icon name="logout" size={14} /> Sair
          </button>
        </div>
        <div className="side-brand-signature">{BRAND_SIGNATURE}</div>
      </div>
    </aside>
  );
});

export function Layout() {
  const { me, logout } = useAuth();
  const location = useLocation();
  const navigate = useNavigate();
  const live = useLiveEvents();
  const isAdmin = atLeast(me?.global_role, "admin");

  const areas = useMemo(() => visibleAreas(me), [me]);
  const { area, screen } = locate(location.pathname);
  const current = useMemo(() => areas.find((a) => a.id === area.id) ?? areas[0], [areas, area.id]);

  const [slug, setSlug, instances] = useContentSlug();
  const instanceIdsKey = instances.map((i) => i.id).join("\0");
  const instanceIds = useMemo(() => (instanceIdsKey ? instanceIdsKey.split("\0") : []), [instanceIdsKey]);

  const slugRef = useRef(slug);
  slugRef.current = slug;
  const currentRef = useRef(current);
  currentRef.current = current;
  const screenRef = useRef(screen);
  screenRef.current = screen;

  const [drawerOpen, setDrawerOpen] = useState(false);
  const closeDrawer = useCallback(() => setDrawerOpen(false), []);
  const toggleDrawer = useCallback(() => setDrawerOpen((v) => !v), []);

  useEffect(() => {
    setDrawerOpen(false);
  }, [location.pathname]);

  useEffect(() => {
    if (!drawerOpen) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setDrawerOpen(false);
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [drawerOpen]);

  const onSelectArea = useCallback(
    (target: Area) => {
      setDrawerOpen(false);
      const first = target.screens[0];
      if (!first) return;
      navigate(screenPath(first, slugRef.current));
    },
    [navigate],
  );

  // Trocar de instancia no Editor mantem a tela (spec §12.2).
  const onChangeSlug = useCallback(
    (s: string) => {
      setDrawerOpen(false);
      setSlug(s);
      if (currentRef.current?.perInstance && screenRef.current) {
        navigate(screenPath(screenRef.current, s));
      }
    },
    [setSlug, navigate],
  );

  const onLogout = useCallback(() => {
    setDrawerOpen(false);
    void logout();
  }, [logout]);

  const health = useQuery({
    queryKey: ["health"],
    queryFn: getHealth,
    refetchInterval: 15_000,
  });
  const displayVersion = resolveDisplayVersion(health.data?.version);

  // Banner persistente de subsistemas pausados: consulta SOMENTE para Admin+ (evita 403/access.denied).
  const serviceStatus = useQuery({
    queryKey: ["service", "status"],
    queryFn: () => api<ServiceStatus>("/v1/service/status"),
    enabled: isAdmin,
    refetchInterval: 15_000,
  });

  const pausedSubsystems = useMemo(
    () => (isAdmin ? (serviceStatus.data?.subsystems?.filter((s) => s.status === "stopped") ?? []) : []),
    [isAdmin, serviceStatus.data],
  );

  const healthAuthErr = health.isError && isHealthAuthError(health.error) ? health.error : null;
  const healthUnauthorized = healthAuthErr?.status === 401;
  const healthForbidden = healthAuthErr?.status === 403;
  const healthUnreachable = health.isError && isHealthUnavailableError(health.error);
  const healthState: DaemonHealthState = health.isSuccess
    ? "ok"
    : healthAuthErr
      ? "restricted"
      : healthUnreachable
        ? "unreachable"
        : "loading";

  return (
    <div className="shell">
      <MobileTopbar
        drawerOpen={drawerOpen}
        onToggleDrawer={toggleDrawer}
        version={displayVersion}
        healthState={healthState}
        live={live}
      />
      {drawerOpen && <div className="drawer-backdrop" aria-hidden="true" onClick={closeDrawer} />}
      <Sidebar
        areas={areas}
        current={current}
        slug={slug}
        instanceIds={instanceIds}
        onSelectArea={onSelectArea}
        onChangeSlug={onChangeSlug}
        version={displayVersion}
        healthState={healthState}
        live={live}
        isAdmin={isAdmin}
        userName={me?.name}
        onLogout={onLogout}
        drawerOpen={drawerOpen}
        onCloseDrawer={closeDrawer}
      />

      <main className="content">
        {healthUnreachable && (
          <div className="card reconnect-banner" role="status">
            <BrandLogo version={displayVersion} compact />
            <div>
              <strong>ToxicLoopZDaemon sem resposta</strong>
              <p className="muted small">Reconectando automaticamente… As instâncias DayZ em execução permanecem online.</p>
            </div>
          </div>
        )}

        {healthUnauthorized && (
          <div className="card restricted-banner" role="alert">
            <strong>Sessão expirada</strong>
            <p className="muted small">
              Sua sessão não está mais autenticada no ToxicLoopZDaemon. Faça login novamente para continuar.
            </p>
          </div>
        )}

        {healthForbidden && (
          <div className="card restricted-banner" role="alert">
            <strong>Acesso restrito</strong>
            <p className="muted small">
              O serviço ToxicLoopZDaemon está acessível, mas sua conta não possui permissão suficiente para acessar este painel. Solicite a atribuição de um papel a um administrador.
            </p>
          </div>
        )}

        {pausedSubsystems.length > 0 && location.pathname !== "/ops/services" && (
          <div className="card alert paused-banner" role="alert">
            <strong>Subsistemas pausados:</strong> {pausedSubsystems.map((s) => s.id).join(", ")}.{" "}
            <Link to="/ops/services">Abrir Serviços</Link>
          </div>
        )}

        <Outlet />
      </main>
    </div>
  );
}
