import { useRef, useState } from "react";
import { NavLink, Outlet, useLocation, useNavigate } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { api } from "../api";
import { useAuth } from "../auth";
import { locate, screenPath, visibleAreas } from "../nav";
import { useContentSlug } from "../contentSlug";
import { Icon } from "./Icon";
import { MenuOverlay } from "./MenuOverlay";
import { useLiveEvents } from "../live";
import logo from "../assets/logo-die.jpg";

export function Layout() {
  const { me, logout } = useAuth();
  const location = useLocation();
  const [open, setOpen] = useState(false);
  const live = useLiveEvents();
  const menuButton = useRef<HTMLButtonElement>(null);
  const areas = visibleAreas(me);
  const { area, screen } = locate(location.pathname);
  const current = areas.find((a) => a.id === area.id) ?? areas[0];
  const navigate = useNavigate();
  const [slug, setSlug, instances] = useContentSlug();
  // trocar de instancia no Editor mantem a tela (spec §12.2)
  const changeSlug = (s: string) => {
    setSlug(s);
    if (current?.perInstance && screen) navigate(screenPath(screen, s));
  };
  const health = useQuery({
    queryKey: ["health"],
    queryFn: () => api<{ version: string }>("/v1/health"),
    refetchInterval: 15_000,
  });

  const close = () => {
    setOpen(false);
    menuButton.current?.focus(); // devolve o foco ao botao (spec §12.2)
  };

  return (
    <div className="shell">
      <aside className="sidebar">
        <div className="brand">
          <img src={logo} alt="Logo do DIE" width={150} height={150} />
          <div className="brand-name">
            TOXICLOOP<span>Z</span>
          </div>
          <div className="brand-sub">DIE · DIVISÃO ADM</div>
        </div>

        <button
          ref={menuButton}
          type="button"
          className="area-btn"
          aria-expanded={open}
          aria-controls="menu-principal"
          onClick={() => setOpen((v) => !v)}
        >
          <Icon name="menu" size={22} color="var(--red)" />
          <span className="area-text">
            <span className="area-kicker">ÁREA</span>
            <span className="area-name">{current?.label.toUpperCase()}</span>
          </span>
          <Icon name="chevron" size={16} color="var(--muted)" />
        </button>

        {current?.perInstance && (
          <label className="side-picker">
            <span>Instância</span>
            <select value={slug} onChange={(e) => changeSlug(e.target.value)} aria-label="Instância do editor">
              {instances.map((i) => (
                <option key={i.id} value={i.id}>
                  {i.id}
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
          <div className="daemon">
            <span className={health.isSuccess ? "dot ok" : "dot bad"} />
            <strong>{health.isSuccess ? "ordd online" : "ordd sem resposta"}</strong>
          </div>
          <div className="mono small">{health.data ? `${/^\d/.test(health.data.version) ? "v" : ""}${health.data.version} · ${live ? "ao vivo" : "sem eventos"}` : "—"}</div>
          <div className="user-row">
            <NavLink to="/ops/account" className="mono small account-link" title="Minha conta">
              {me?.name}
            </NavLink>
            <button type="button" className="link-btn" onClick={() => void logout()}>
              <Icon name="logout" size={14} /> Sair
            </button>
          </div>
        </div>
      </aside>

      {open && (
        <MenuOverlay id="menu-principal" areas={areas} currentArea={current?.id ?? "ops"} onClose={close} slug={slug} instances={instances} onSlug={changeSlug} />
      )}

      <main className="content">
        <Outlet />
      </main>
    </div>
  );
}