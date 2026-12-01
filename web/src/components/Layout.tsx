import { memo, useCallback, useMemo, useRef } from "react";
import { Link, NavLink, Outlet, useLocation, useNavigate } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { api, type ServiceStatus } from "../api";
import { useAuth } from "../auth";
import { atLeast } from "../roles";
import { locate, screenPath, visibleAreas, type Area } from "../nav";
import { useContentSlug } from "../contentSlug";
import { useLiveEvents } from "../live";
import { Icon } from "./Icon";
import { BrandLogo } from "./BrandLogo";
import { AreaSwitcher } from "./AreaSwitcher";

export interface SidebarProps {
  areas: Area[];
  current: Area | undefined;
  slug: string;
  instanceIds: string[];
  onSelectArea: (area: Area) => void;
  onChangeSlug: (slug: string) => void;
  version?: string;
  healthOk: boolean;
  live: boolean;
  isAdmin: boolean;
  userName?: string;
  onLogout: () => void;
}

export const Sidebar = memo(function Sidebar({
  areas,
  current,
  slug,
  instanceIds,
  onSelectArea,
  onChangeSlug,
  version,
  healthOk,
  live,
  isAdmin,
  userName,
  onLogout,
}: SidebarProps) {
  const statusText = healthOk ? (live ? "ordd · ao vivo" : "ordd · online") : "ordd · sem resposta";

  return (
    <aside className="sidebar">
      <div className="side-top">
        <BrandLogo version={version} />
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
          <NavLink key={s.id} to={screenPath(s, slug)}>
            <Icon name={s.icon} />
            {s.label}
          </NavLink>
        ))}
      </nav>

      <div className="side-footer">
        {isAdmin ? (
          <NavLink to="/ops/services" className="daemon daemon-link" title="Gerenciar serviços do daemon">
            <span className={healthOk ? "dot ok" : "dot bad"} />
            <strong className="mono small">{statusText}</strong>
          </NavLink>
        ) : (
          <div className="daemon">
            <span className={healthOk ? "dot ok" : "dot bad"} />
            <strong className="mono small">{statusText}</strong>
          </div>
        )}
        <div className="user-row">
          <NavLink to="/ops/account" className="mono small account-link" title="Minha conta">
            {userName}
          </NavLink>
          <button type="button" className="link-btn" onClick={onLogout}>
            <Icon name="logout" size={14} /> Sair
          </button>
        </div>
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

  const onSelectArea = useCallback(
    (target: Area) => {
      const first = target.screens[0];
      if (!first) return;
      navigate(screenPath(first, slugRef.current));
    },
    [navigate],
  );

  // Trocar de instancia no Editor mantem a tela (spec §12.2).
  const onChangeSlug = useCallback(
    (s: string) => {
      setSlug(s);
      if (currentRef.current?.perInstance && screenRef.current) {
        navigate(screenPath(screenRef.current, s));
      }
    },
    [setSlug, navigate],
  );

  const onLogout = useCallback(() => {
    void logout();
  }, [logout]);

  const health = useQuery({
    queryKey: ["health"],
    queryFn: () => api<{ version: string }>("/v1/health"),
    refetchInterval: 15_000,
  });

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

  return (
    <div className="shell">
      <Sidebar
        areas={areas}
        current={current}
        slug={slug}
        instanceIds={instanceIds}
        onSelectArea={onSelectArea}
        onChangeSlug={onChangeSlug}
        version={health.data?.version}
        healthOk={health.isSuccess}
        live={live}
        isAdmin={isAdmin}
        userName={me?.name}
        onLogout={onLogout}
      />

      <main className="content">
        {health.isError && (
          <div className="card reconnect-banner" role="status">
            <BrandLogo version={health.data?.version} compact />
            <div>
              <strong>ToxicLoopZDaemon sem resposta</strong>
              <p className="muted small">Reconectando automaticamente… As instâncias DayZ em execução permanecem online.</p>
            </div>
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
