import { memo, useCallback, useEffect, useRef, useState, type KeyboardEvent } from "react";
import type { Area, AreaId } from "../nav";
import { Icon } from "./Icon";

export interface AreaSwitcherProps {
  areas: Area[];
  currentArea: AreaId;
  onSelectArea: (area: Area) => void;
}

/**
 * Comutador compacto de areas (CR-001 §12.9):
 * abre exclusivamente um dropdown compacto contendo apenas as 2 areas
 * (Infra & Operacoes e Editor de Conteudo), sem overlay de tela cheia e sem listar subtelas.
 */
export const AreaSwitcher = memo(function AreaSwitcher({ areas, currentArea, onSelectArea }: AreaSwitcherProps) {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const btnRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const current = areas.find((a) => a.id === currentArea) ?? areas[0];

  const close = useCallback((returnFocus: boolean) => {
    setOpen(false);
    if (returnFocus) {
      btnRef.current?.focus();
    }
  }, []);

  useEffect(() => {
    if (!open) return;
    const onDocMouseDown = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    const onDocKeyDown = (e: globalThis.KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        close(true);
      }
    };
    document.addEventListener("mousedown", onDocMouseDown);
    document.addEventListener("keydown", onDocKeyDown);
    return () => {
      document.removeEventListener("mousedown", onDocMouseDown);
      document.removeEventListener("keydown", onDocKeyDown);
    };
  }, [open, close]);

  useEffect(() => {
    if (!open) return;
    const active =
      menuRef.current?.querySelector<HTMLButtonElement>('button[aria-checked="true"]') ??
      menuRef.current?.querySelector<HTMLButtonElement>("button");
    active?.focus();
  }, [open]);

  const handleMenuKeyDown = useCallback(
    (e: KeyboardEvent<HTMLDivElement>) => {
      const items = Array.from(menuRef.current?.querySelectorAll<HTMLButtonElement>("button") ?? []);
      if (items.length === 0) return;
      const idx = items.indexOf(document.activeElement as HTMLButtonElement);
      if (e.key === "ArrowDown") {
        e.preventDefault();
        items[(idx + 1) % items.length]?.focus();
      } else if (e.key === "ArrowUp") {
        e.preventDefault();
        items[(idx - 1 + items.length) % items.length]?.focus();
      } else if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        close(true);
      }
    },
    [close],
  );

  const handleSelect = useCallback(
    (area: Area) => {
      setOpen(false);
      onSelectArea(area);
    },
    [onSelectArea],
  );

  return (
    <div className="area-switcher" ref={rootRef}>
      <button
        ref={btnRef}
        type="button"
        className="area-btn"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls="area-switcher-menu"
        onClick={() => setOpen((v) => !v)}
      >
        <Icon name="menu" size={20} color="var(--red)" />
        <span className="area-text">
          <span className="area-kicker">ÁREA</span>
          <span className="area-name">{current?.label ?? ""}</span>
        </span>
        <Icon name="chevron" size={16} color="var(--muted)" />
      </button>

      {open && (
        <div
          id="area-switcher-menu"
          ref={menuRef}
          className="area-dropdown"
          role="menu"
          aria-label="Selecionar área"
          onKeyDown={handleMenuKeyDown}
        >
          {areas.map((a) => {
            const active = a.id === currentArea;
            return (
              <button
                key={a.id}
                type="button"
                role="menuitemradio"
                aria-checked={active}
                className={active ? "area-option active" : "area-option"}
                onClick={() => handleSelect(a)}
              >
                <span>{a.label}</span>
                {active && <span className="tag">atual</span>}
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
});
