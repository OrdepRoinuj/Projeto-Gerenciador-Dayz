import { useEffect, useMemo, useRef, useState } from "react";
import { useParams, useSearchParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import L from "leaflet";
import "leaflet/dist/leaflet.css";
import { api, ApiError, apiUpload } from "../api";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { useXmlFile } from "../xml";
import { eventGroups, playerGroups, posXML, toLatLng, type SpawnGroup, type SpawnPoint } from "../spawns";
import { FileHead } from "../components/FileHead";
import { mapImageBlobQueryKey, useMapImageUrl } from "../hooks/useMapImageUrl";

interface MapInfo {
  map: string;
  world_size: number;
  source: "configured" | "builtin" | "unknown";
  has_image: boolean;
}

const sections = [
  { id: "fresh", label: "Personagem novo (fresh)" },
  { id: "hop", label: "Troca de servidor (hop)" },
  { id: "travel", label: "Viagem (travel)" },
];

type MapUiErrorKind = "auth" | "conflict" | "limit" | "rate_limit" | "network" | "validation";

function mapErrInfo(e: unknown): { kind: MapUiErrorKind; message: string } | null {
  if (!e) return null;
  if (e instanceof ApiError) {
    if (e.status === 401 || e.status === 403) {
      return { kind: "auth", message: `Acesso restrito (${e.status}): ${e.message || "permissão insuficiente"}` };
    }
    if (e.status === 409 || e.status === 412) {
      return { kind: "conflict", message: `Conflito / revisão desatualizada (${e.status}): ${e.message}` };
    }
    if (e.status === 413) {
      return { kind: "limit", message: `Imagem excede o limite permitido (413): ${e.message || "máximo 32 MB"}` };
    }
    if (e.status === 429) {
      return { kind: "rate_limit", message: `Muitos uploads simultâneos (429): ${e.message || "aguarde e tente novamente"}` };
    }
    if (e.status === 0 || e.status >= 500) {
      return { kind: "network", message: `Serviço indisponível (${e.status || "rede"}): ${e.message || "falha no servidor"}` };
    }
    return { kind: "validation", message: e.message };
  }
  return { kind: "network", message: "Serviço indisponível ou falha de rede." };
}

const errText = (e: unknown) => mapErrInfo(e)?.message ?? null;

export function ContentMap() {
  const { slug = "" } = useParams();
  const [searchParams] = useSearchParams();
  const initialLayer = searchParams.get("layer") === "event" ? "event" : "player";
  const initialSectionParam = searchParams.get("section") ?? "";
  const initialSection = sections.some((s) => s.id === initialSectionParam) ? initialSectionParam : "fresh";
  const initialGroup = searchParams.get("event") ?? searchParams.get("group") ?? "";
  const focusX = searchParams.get("x");
  const focusZ = searchParams.get("z");

  const { me } = useAuth();
  const canEdit = atLeast(roleFor(me, slug), "admin");
  const canConfigure = atLeast(me?.global_role ?? "none", "admin");
  const qc = useQueryClient();
  const info = useQuery({ queryKey: ["content", slug, "map"], queryFn: () => api<MapInfo>(`/v1/instances/${slug}/content/map`), enabled: !!slug, retry: false });
  const map = info.data?.map ?? "";
  const size = info.data?.world_size || 0;

  const [layer, setLayer] = useState<"player" | "event">(initialLayer);
  const [section, setSection] = useState(initialSection);
  const players = useXmlFile(slug, "cfgplayerspawnpoints.xml");
  const events = useXmlFile(slug, "cfgeventspawns.xml");
  const file = layer === "player" ? players : events;
  const groups: SpawnGroup[] = useMemo(() => (layer === "player" ? playerGroups(players.view?.root, section) : eventGroups(events.view?.root)), [layer, section, players.view, events.view]);
  const [groupLabel, setGroupLabel] = useState(initialGroup);
  const group =
    groups.find((g) => g.label.toLowerCase() === groupLabel.toLowerCase()) ??
    (layer === "player" ? undefined : groups.find((g) => g.points.length > 0));
  const [selected, setSelected] = useState<SpawnPoint | null>(null);
  const [adding, setAdding] = useState(false);
  const autoPickedPoint = useRef("");

  useEffect(() => {
    setLayer(initialLayer);
    setSection(initialSection);
    setGroupLabel(initialGroup);
  }, [initialLayer, initialSection, initialGroup]);

  // pontos mostrados: grupos de jogador todos (o escolhido em destaque); eventos so o escolhido
  const shown = layer === "player" ? groups.flatMap((g) => g.points) : (group?.points ?? []);

  useEffect(() => {
    if (focusX === null || focusZ === null) return;
    const sig = `${layer}|${section}|${groupLabel}|${focusX}|${focusZ}`;
    if (autoPickedPoint.current === sig || shown.length === 0) return;
    const tx = Number(focusX);
    const tz = Number(focusZ);
    if (!Number.isFinite(tx) || !Number.isFinite(tz)) return;
    const hit = shown.find((p) => Math.abs(p.x - tx) < 0.01 && Math.abs(p.z - tz) < 0.01);
    if (hit) {
      autoPickedPoint.current = sig;
      setSelected(hit);
    }
  }, [focusX, focusZ, layer, section, groupLabel, shown]);

  const add = (x: number, z: number) => {
    if (!group || !canEdit) return;
    file.edit.mutate([{ op: "append", path: group.path, xml: posXML(x, z, layer === "event") }]);
  };
  const remove = () => {
    if (!selected) return;
    file.edit.mutate([{ op: "remove", path: selected.path }], { onSuccess: () => setSelected(null) });
  };

  return (
    <>
      <FileHead title="Spawns no mapa" slug={slug} view={file.view} extra={map && <span className="mono"> · {map}</span>} />
      {(info.error || file.loadError || file.view?.error) && <div className="card alert">{errText(info.error) ?? file.loadError ?? file.view?.error}</div>}
      {info.data && (
        <MapSettings
          info={info.data}
          canConfigure={canConfigure}
          onSaved={(kind) => {
            void qc.invalidateQueries({ queryKey: ["content", slug, "map"] });
            void qc.invalidateQueries({ queryKey: ["content-territories"] });
            if (kind === "image") {
              void qc.invalidateQueries({ queryKey: mapImageBlobQueryKey(info.data.map) });
            }
          }}
        />
      )}
      <div className="card inline-form">
        <div className="tabs compact" role="tablist" aria-label="Camada">
          <button type="button" role="tab" aria-selected={layer === "player"} className={layer === "player" ? "tab active" : "tab"} onClick={() => (setLayer("player"), setGroupLabel(""), setSelected(null), setAdding(false))}>
            Jogadores
          </button>
          <button type="button" role="tab" aria-selected={layer === "event"} className={layer === "event" ? "tab active" : "tab"} onClick={() => (setLayer("event"), setGroupLabel(""), setSelected(null), setAdding(false))}>
            Eventos
          </button>
        </div>
        {layer === "player" && (
          <select aria-label="Seção" value={section} onChange={(e) => (setSection(e.target.value), setGroupLabel(""), setSelected(null))}>
            {sections.map((s) => (
              <option key={s.id} value={s.id}>
                {s.label}
              </option>
            ))}
          </select>
        )}
        <select aria-label={layer === "player" ? "Grupo" : "Evento"} value={group?.label ?? ""} onChange={(e) => (setGroupLabel(e.target.value), setSelected(null))}>
          {layer === "player" && <option value="">todos os grupos</option>}
          {groups.map((g) => (
            <option key={g.label} value={g.label}>
              {g.label} ({g.points.length})
            </option>
          ))}
        </select>
        {canEdit && (
          <label className="check">
            <input type="checkbox" checked={adding} disabled={!group || size <= 0} onChange={(e) => setAdding(e.target.checked)} /> clique no mapa adiciona ponto{group ? ` em ${group.label}` : " (escolha um grupo)"}
          </label>
        )}
        <span className="grow" />
        <span className="small muted">{shown.length} ponto(s)</span>
      </div>
      {file.view && !file.view.exists && <div className="card notice">Esta missão não tem {file.view.path}.</div>}
      {size > 0 ? (
        <SpawnMap
          map={map}
          size={size}
          hasImage={!!info.data?.has_image}
          points={shown}
          highlight={layer === "player" ? group?.label : undefined}
          selected={selected}
          onSelect={setSelected}
          onAdd={adding ? add : undefined}
        />
      ) : (
        info.data && <div className="card notice">Configure o tamanho do mundo deste mapa para posicionar os pontos.</div>
      )}
      {selected && (
        <div className="card inline-form">
          <span className="strong">{selected.owner}</span>
          <span className="mono small">
            x {selected.x.toFixed(2)} · z {selected.z.toFixed(2)}
          </span>
          {canEdit && (
            <button type="button" className="btn danger" disabled={file.edit.isPending} onClick={remove}>
              Remover ponto
            </button>
          )}
          <button type="button" className="btn" onClick={() => setSelected(null)}>
            Fechar
          </button>
        </div>
      )}
      {file.editError && <div className="form-error">{file.editError}</div>}
      <p className="small muted">As mudanças vão para o rascunho; o arquivo só muda no disco ao publicar. A imagem do mapa é enviada por você e fica só neste servidor.</p>
    </>
  );
}

function MapSettings({ info, canConfigure, onSaved }: { info: MapInfo; canConfigure: boolean; onSaved: (kind: "size" | "image") => void }) {
  const [sizeText, setSizeText] = useState(info.world_size ? String(info.world_size) : "");
  const save = useMutation({
    mutationFn: () => api(`/v1/maps/${encodeURIComponent(info.map)}`, { method: "PUT", body: { world_size: Number(sizeText) } }),
    onSuccess: () => onSaved("size"),
  });
  const upload = useMutation({
    mutationFn: (f: File) => apiUpload(`/v1/maps/${encodeURIComponent(info.map)}/image`, f),
    onSuccess: () => onSaved("image"),
  });
  const source = { configured: "configurado", builtin: "padrão do ToxicLoopZ", unknown: "desconhecido" }[info.source];
  const activeErr = mapErrInfo(save.error) ?? mapErrInfo(upload.error);
  return (
    <div className="card inline-form">
      <span className="small">
        Mapa <span className="mono strong">{info.map}</span> · mundo {info.world_size ? `${info.world_size} m` : "?"} ({source}) · {info.has_image ? "com imagem" : "sem imagem"}
      </span>
      {canConfigure && (
        <>
          <label className="inline-label">
            lado do mundo (m)
            <input aria-label="Tamanho do mundo" className="num-input" value={sizeText} onChange={(e) => setSizeText(e.target.value)} />
          </label>
          <button type="button" className="btn" disabled={!/^\d+(\.\d+)?$/.test(sizeText) || Number(sizeText) === info.world_size || save.isPending} onClick={() => save.mutate()}>
            Salvar tamanho
          </button>
          <label className="btn file-btn">
            {upload.isPending ? "Enviando…" : info.has_image ? "Trocar imagem" : "Enviar imagem"}
            <input
              type="file"
              accept="image/png,image/jpeg,image/webp"
              hidden
              disabled={upload.isPending}
              onChange={(e) => {
                const file = e.target.files?.[0];
                e.currentTarget.value = "";
                if (file) upload.mutate(file);
              }}
            />
          </label>
        </>
      )}
      {activeErr && (
        <span className="form-error" role="alert" data-error-kind={activeErr.kind}>
          {activeErr.message}
        </span>
      )}
      {!info.has_image && <span className="small muted">Envie uma imagem quadrada do mapa inteiro (PNG, JPEG ou WebP, até 32 MB), com o norte para cima.</span>}
    </div>
  );
}

interface MapProps {
  map: string;
  size: number;
  hasImage: boolean;
  points: SpawnPoint[];
  highlight?: string;
  selected: SpawnPoint | null;
  onSelect: (p: SpawnPoint) => void;
  onAdd?: (x: number, z: number) => void;
}

/** Leaflet com CRS.Simple: 1 unidade = 1 metro; lat = z, lng = x. */
function SpawnMap({ map, size, hasImage, points, highlight, selected, onSelect, onAdd }: MapProps) {
  const div = useRef<HTMLDivElement>(null);
  const lmap = useRef<L.Map | null>(null);
  const layer = useRef<L.LayerGroup | null>(null);
  const overlay = useRef<L.Layer | null>(null);
  const renderer = useRef<L.Canvas | null>(null);
  const handlers = useRef({ onSelect, onAdd });
  handlers.current = { onSelect, onAdd };
  const [cursor, setCursor] = useState<[number, number] | null>(null);

  const imgUrl = useMapImageUrl(map, hasImage);

  useEffect(() => {
    if (!div.current) return;
    const m = L.map(div.current, { crs: L.CRS.Simple, minZoom: -6, maxZoom: 3, zoomSnap: 0.25, attributionControl: false });
    const bounds = L.latLngBounds([0, 0], [size, size]);
    m.setMaxBounds(bounds.pad(0.2));
    m.fitBounds(bounds);
    m.on("click", (e: L.LeafletMouseEvent) => handlers.current.onAdd?.(e.latlng.lng, e.latlng.lat));
    m.on("mousemove", (e: L.LeafletMouseEvent) => setCursor([e.latlng.lng, e.latlng.lat]));
    m.on("mouseout", () => setCursor(null));
    renderer.current = L.canvas({ padding: 0.5 });
    layer.current = L.layerGroup().addTo(m);
    lmap.current = m;
    return () => {
      overlay.current?.remove();
      overlay.current = null;
      m.remove();
      lmap.current = null;
      layer.current = null;
      renderer.current = null;
    };
  }, [size]);

  useEffect(() => {
    const m = lmap.current;
    if (!m) return;
    const bounds = L.latLngBounds([0, 0], [size, size]);
    m.setMaxBounds(bounds.pad(0.2));
    m.fitBounds(bounds);
    const next = imgUrl
      ? L.imageOverlay(imgUrl, bounds).addTo(m)
      : L.rectangle(bounds, { color: "#555", weight: 1, fill: true, fillColor: "#1b1d22", fillOpacity: 1, interactive: false }).addTo(m);
    if (imgUrl) {
      next.bringToBack?.();
    }
    overlay.current = next;
    return () => {
      next.remove();
      if (overlay.current === next) overlay.current = null;
    };
  }, [size, imgUrl]);

  useEffect(() => {
    const g = layer.current;
    const r = renderer.current;
    if (!g || !r) return;
    g.clearLayers();
    for (const p of points) {
      const isSel = selected !== null && p.owner === selected.owner && p.x === selected.x && p.z === selected.z;
      const dim = highlight !== undefined && p.owner !== highlight;
      const color = isSel ? "#ffd60a" : dim ? "#8b8d98" : "#e5484d";
      L.circleMarker(toLatLng(p.x, p.z), { renderer: r, radius: isSel ? 7 : 5, color, weight: 2, fillColor: color, fillOpacity: dim ? 0.3 : 0.7 })
        .bindTooltip(`${p.owner} · ${p.x.toFixed(0)}, ${p.z.toFixed(0)}`)
        .on("click", (e) => {
          L.DomEvent.stopPropagation(e);
          handlers.current.onSelect(p);
        })
        .addTo(g);
    }
  }, [size, points, highlight, selected]);

  return (
    <div className="card map-card">
      <div ref={div} className={onAdd ? "spawn-map adding" : "spawn-map"} aria-label="Mapa de spawns" />
      <div className="map-cursor mono small">{cursor ? `x ${cursor[0].toFixed(0)} · z ${cursor[1].toFixed(0)}` : " "}</div>
    </div>
  );
}
