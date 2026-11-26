import { useEffect, useRef, type KeyboardEvent } from "react";
import { NavLink } from "react-router";
import type { Instance } from "../api";
import { screenPath, type Area, type AreaId } from "../nav";

interface Props {
  id: string;
  areas: Area[];
  currentArea: AreaId;
  onClose: () => void;
  /** Instancia das areas por instancia (Editor) e a lista para o seletor. */
  slug?: string;
  instances?: Instance[];
  onSlug?: (s: string) => void;
}

/**
 * Menu hamburguer (spec §12.2): painel sobre o conteudo com as duas areas e suas telas.
 * Fecha com Esc, clique fora ou ao escolher uma tela; o foco fica preso no painel e as setas
 * andam entre os itens.
 */
export function MenuOverlay({ id, areas, currentArea, onClose, slug = "", instances = [], onSlug }: Props) {
  const panel = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const first = panel.current?.querySelector<HTMLElement>('a[aria-current="page"]') ?? panel.current?.querySelector<HTMLElement>("a, button");
    first?.focus();
  }, []);

  const focusables = () => Array.from(panel.current?.querySelectorAll<HTMLElement>("a, button, select") ?? []);

  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const items = focusables();
    const idx = items.indexOf(document.activeElement as HTMLElement);
    const inSelect = (document.activeElement as HTMLElement | null)?.tagName === "SELECT";
    switch (e.key) {
      case "Escape":
        e.preventDefault();
        onClose();
        return;
      case "ArrowDown":
        if (inSelect) return;
        e.preventDefault();
        items[(idx + 1) % items.length]?.focus();
        return;
      case "ArrowUp":
        if (inSelect) return;
        e.preventDefault();
        items[(idx - 1 + items.length) % items.length]?.focus();
        return;
      case "Tab": {
        // foco preso no painel
        if (items.length === 0) return;
        const last = items.length - 1;
        if (e.shiftKey && idx <= 0) {
          e.preventDefault();
          items[last].focus();
        } else if (!e.shiftKey && idx === last) {
          e.preventDefault();
          items[0].focus();
        }
      }
    }
  };

  return (
    <div className="menu-backdrop" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div id={id} ref={panel} className="menu-panel" role="dialog" aria-modal="true" aria-label="Menu" onKeyDown={onKeyDown}>
        <div className="menu-head">
          <h2>Menu</h2>
          <button type="button" className="icon-btn" aria-label="Fechar menu" onClick={onClose}>
            ✕
          </button>
        </div>
        <div className="menu-areas">
          {areas.map((a) => (
            <section key={a.id} aria-label={a.label}>
              <h3>
                {a.label}
                {a.id === currentArea && <span className="tag">atual</span>}
              </h3>
              {a.perInstance && onSlug && (
                <label className="menu-picker">
                  <span>Instância</span>
                  <select value={slug} onChange={(e) => onSlug(e.target.value)}>
                    {instances.map((i) => (
                      <option key={i.id} value={i.id}>
                        {i.id}
                      </option>
                    ))}
                  </select>
                </label>
              )}
              <ul>
                {a.screens.map((s) => (
                  <li key={s.id}>
                    <NavLink to={screenPath(s, slug)} onClick={onClose}>
                      {s.label}
                    </NavLink>
                  </li>
                ))}
              </ul>
            </section>
          ))}
        </div>
      </div>
    </div>
  );
}