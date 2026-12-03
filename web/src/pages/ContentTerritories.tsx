import { useEffect, useMemo, useRef, useState } from "react";
import { Link, useParams, useSearchParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import L from "leaflet";
import "leaflet/dist/leaflet.css";
import {
  ApiError,
  getTerritories,
  saveTerritoryZone,
  type SaveTerritoryZoneRequest,
  type TerritoryCategory,
  type TerritoryFile,
  type TerritoryZone,
} from "../api";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { useMapImageUrl } from "../hooks/useMapImageUrl";

const CATEGORY_LABEL: Record<TerritoryCategory, string> = {
  infected: "Infectados",
  wolves: "Lobos",
  bears: "Ursos",
  fauna: "Fauna",
};

interface FlatZone {
  key: string;
  file: TerritoryFile;
  groupIndex: number;
  colorHex: string;
  zone: TerritoryZone;
}

interface ZoneFormState {
  mode: "edit" | "add";
  file: string;
  groupIndex: number;
  zoneIndex: number;
  name: string;
  x: string;
  z: string;
  r: string;
  smin: string;
  smax: string;
  dmin: string;
  dmax: string;
}

function formatError(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.status === 401) return "Sessão expirada ou não autenticado (401). Faça login novamente.";
    if (err.status === 403) return "Acesso negado (403): apenas perfis Admin ou Owner podem alterar territórios.";
    if (err.status === 409) return "O rascunho mudou desde a última leitura (409). Recarregue os territórios e tente novamente.";
    return err.message;
  }
  if (err instanceof Error) {
    if (/failed to fetch|network/i.test(err.message)) {
      return "Falha de rede ao comunicar com o daemon. Verifique se o serviço está acessível.";
    }
    return err.message;
  }
  return "Erro inesperado ao carregar ou salvar territórios.";
}

function validateForm(form: ZoneFormState): string | null {
  const name = form.name.trim();
  if (!name) return "Informe o nome da zona.";
  if (name.length > 128) return "O nome da zona deve ter no máximo 128 caracteres.";
  const x = Number(form.x);
  const z = Number(form.z);
  const r = Number(form.r);
  const smin = Number(form.smin);
  const smax = Number(form.smax);
  const dmin = Number(form.dmin);
  const dmax = Number(form.dmax);
  if (!Number.isFinite(x) || x < 0) return "Coordenada X deve ser um número >= 0.";
  if (!Number.isFinite(z) || z < 0) return "Coordenada Z deve ser um número >= 0.";
  if (!Number.isFinite(r) || r <= 0) return "Raio (r) deve ser maior que 0.";
  if (!Number.isInteger(smin) || smin < 0 || !Number.isInteger(smax) || smax < 0) {
    return "smin e smax devem ser inteiros >= 0.";
  }
  if (smin > smax) return "smin não pode ser maior que smax.";
  if (!Number.isInteger(dmin) || dmin < 0 || !Number.isInteger(dmax) || dmax < 0) {
    return "dmin e dmax devem ser inteiros >= 0.";
  }
  if (dmin > dmax) return "dmin não pode ser maior que dmax.";
  return null;
}

function zoneToForm(item: FlatZone): ZoneFormState {
  return {
    mode: "edit",
    file: item.file.path,
    groupIndex: item.groupIndex,
    zoneIndex: item.zone.zone_index,
    name: item.zone.name,
    x: String(item.zone.x),
    z: String(item.zone.z),
    r: String(item.zone.r),
    smin: String(item.zone.smin),
    smax: String(item.zone.smax),
    dmin: String(item.zone.dmin),
    dmax: String(item.zone.dmax),
  };
}

function newZoneForm(file: TerritoryFile, worldSize: number): ZoneFormState {
  const mid = worldSize > 0 ? Math.round(worldSize / 2) : 5000;
  return {
    mode: "add",
    file: file.path,
    groupIndex: 0,
    zoneIndex: -1,
    name: `${file.name}Zone`,
    x: String(mid),
    z: String(mid),
    r: "120",
    smin: "0",
    smax: "0",
    dmin: "2",
    dmax: "4",
  };
}

export function ContentTerritories() {
  const { slug = "" } = useParams();
  const [searchParams] = useSearchParams();
  const initialFile = searchParams.get("file") ?? "";
  const { me } = useAuth();
  const qc = useQueryClient();
  const canEdit = atLeast(roleFor(me, slug), "admin");

  const territories = useQuery({
    queryKey: ["content-territories", slug],
    queryFn: () => getTerritories(slug),
    enabled: !!slug,
  });

  const [hiddenFiles, setHiddenFiles] = useState<Record<string, boolean>>({});
  const [search, setSearch] = useState(initialFile);
  const [selectedKey, setSelectedKey] = useState<string | null>(null);
  const [form, setForm] = useState<ZoneFormState | null>(null);
  const [pickCoords, setPickCoords] = useState(false);
  const [savedNotice, setSavedNotice] = useState<string | null>(null);
  const [mutationErr, setMutationErr] = useState<string | null>(null);

  const mapHost = useRef<HTMLDivElement>(null);
  const mapRef = useRef<L.Map | null>(null);
  const overlayRef = useRef<L.Layer | null>(null);
  const zonesLayerRef = useRef<L.LayerGroup | null>(null);
  const previewLayerRef = useRef<L.LayerGroup | null>(null);
  const rendererRef = useRef<L.Canvas | null>(null);
  const pickCoordsRef = useRef(false);
  const canEditRef = useRef(false);

  pickCoordsRef.current = pickCoords;
  canEditRef.current = canEdit;

  const data = territories.data;
  const worldSize = data && data.world_size > 0 ? data.world_size : 15360;
  const hasMapContainer = Boolean(data && data.files.length > 0);
  const mapImgUrl = useMapImageUrl(data?.world, Boolean(data?.has_map_image));

  const allZones = useMemo<FlatZone[]>(() => {
    if (!data) return [];
    const out: FlatZone[] = [];
    for (const file of data.files) {
      for (const grp of file.groups) {
        for (const zone of grp.zones) {
          out.push({
            key: `${file.path}#${grp.index}#${zone.zone_index}`,
            file,
            groupIndex: grp.index,
            colorHex: grp.color_hex || file.color_hex || "#e11d48",
            zone,
          });
        }
      }
    }
    return out;
  }, [data]);

  const visibleZones = useMemo(() => {
    const q = search.trim().toLowerCase();
    return allZones.filter((item) => {
      if (hiddenFiles[item.file.path]) return false;
      if (!q) return true;
      return (
        item.zone.name.toLowerCase().includes(q) ||
        item.file.name.toLowerCase().includes(q) ||
        item.file.path.toLowerCase().includes(q)
      );
    });
  }, [allZones, hiddenFiles, search]);

  // Inicializa Leaflet CRS.Simple
  useEffect(() => {
    const host = mapHost.current;
    if (!host || !hasMapContainer) return;

    const map = L.map(host, {
      crs: L.CRS.Simple,
      minZoom: -6,
      maxZoom: 3,
      zoomSnap: 0.25,
      attributionControl: false,
    });
    const bounds = L.latLngBounds([0, 0], [worldSize, worldSize]);
    map.fitBounds(bounds);

    const renderer = L.canvas({ padding: 0.5 });
    const zonesLayer = L.layerGroup().addTo(map);
    const previewLayer = L.layerGroup().addTo(map);

    map.on("click", (e: L.LeafletMouseEvent) => {
      if (!canEditRef.current || !pickCoordsRef.current) return;
      const nx = Math.max(0, Math.round(e.latlng.lng * 10) / 10);
      const nz = Math.max(0, Math.round(e.latlng.lat * 10) / 10);
      setForm((prev) => (prev ? { ...prev, x: String(nx), z: String(nz) } : prev));
    });

    mapRef.current = map;
    rendererRef.current = renderer;
    zonesLayerRef.current = zonesLayer;
    previewLayerRef.current = previewLayer;

    return () => {
      overlayRef.current?.remove();
      overlayRef.current = null;
      map.remove();
      mapRef.current = null;
      rendererRef.current = null;
      zonesLayerRef.current = null;
      previewLayerRef.current = null;
    };
  }, [hasMapContainer, data?.world, worldSize]);

  // Atualiza a imagem de fundo do mapa sem recriar camadas de zonas
  useEffect(() => {
    const map = mapRef.current;
    if (!map || !hasMapContainer) return;

    const bounds = L.latLngBounds([0, 0], [worldSize, worldSize]);
    const next = mapImgUrl
      ? L.imageOverlay(mapImgUrl, bounds).addTo(map)
      : L.rectangle(bounds, {
          color: "#555",
          weight: 1,
          fill: true,
          fillColor: "#1b1d22",
          fillOpacity: 1,
          interactive: false,
        }).addTo(map);
    next.bringToBack?.();
    overlayRef.current = next;
    map.fitBounds(bounds);

    return () => {
      next.remove();
      if (overlayRef.current === next) overlayRef.current = null;
    };
  }, [hasMapContainer, data?.world, worldSize, mapImgUrl]);

  // Desenha os circulos das zonas visiveis
  useEffect(() => {
    const layer = zonesLayerRef.current;
    const renderer = rendererRef.current;
    if (!layer || !renderer) return;
    layer.clearLayers();

    for (const item of visibleZones) {
      const isSelected = item.key === selectedKey && form?.mode !== "add";
      const circle = L.circle([item.zone.z, item.zone.x], {
        renderer,
        radius: Math.max(1, item.zone.r),
        color: isSelected ? "#ffffff" : item.colorHex,
        weight: isSelected ? 2.5 : 1.5,
        fillColor: item.colorHex,
        fillOpacity: isSelected ? 0.35 : 0.18,
      });
      circle.bindTooltip(
        `${item.zone.name} (${item.file.name}) · x=${item.zone.x} z=${item.zone.z} r=${item.zone.r}m · d=${item.zone.dmin}-${item.zone.dmax}`,
      );
      circle.on("click", (ev) => {
        L.DomEvent.stopPropagation(ev);
        if (canEditRef.current && pickCoordsRef.current) {
          const nx = Math.max(0, Math.round(ev.latlng.lng * 10) / 10);
          const nz = Math.max(0, Math.round(ev.latlng.lat * 10) / 10);
          setForm((prev) => (prev ? { ...prev, x: String(nx), z: String(nz) } : prev));
          return;
        }
        setSelectedKey(item.key);
        setForm(zoneToForm(item));
        setMutationErr(null);
      });
      circle.addTo(layer);
    }
  }, [hasMapContainer, data?.world, worldSize, visibleZones, selectedKey, form?.mode]);

  // Preview tracejado da zona sendo editada ou adicionada
  useEffect(() => {
    const layer = previewLayerRef.current;
    const renderer = rendererRef.current;
    if (!layer || !renderer) return;
    layer.clearLayers();
    if (!form) return;

    const x = Number(form.x);
    const z = Number(form.z);
    const r = Number(form.r);
    if (!Number.isFinite(x) || !Number.isFinite(z) || !Number.isFinite(r) || x < 0 || z < 0 || r <= 0) {
      return;
    }
    L.circle([z, x], {
      renderer,
      radius: r,
      color: "#ff4d5a",
      weight: 2,
      dashArray: "6 4",
      fillColor: "#ff4d5a",
      fillOpacity: 0.12,
      interactive: false,
    }).addTo(layer);
  }, [hasMapContainer, data?.world, worldSize, form?.x, form?.z, form?.r, form?.mode]);

  const mutation = useMutation({
    mutationFn: (req: SaveTerritoryZoneRequest) => saveTerritoryZone(slug, req),
    onSuccess: (res) => {
      setMutationErr(null);
      const verb =
        res.action === "add"
          ? "Zona adicionada ao rascunho"
          : res.action === "delete"
            ? "Zona removida no rascunho"
            : "Zona atualizada no rascunho";
      setSavedNotice(`${verb} (${res.file}). Publique o rascunho para aplicar em mpmissions/.`);
      setPickCoords(false);
      if (res.action === "delete") {
        setSelectedKey(null);
        setForm(null);
      } else {
        setSelectedKey(`${res.file}#${res.group_index}#${res.zone_index}`);
      }
      qc.invalidateQueries({ queryKey: ["content-territories", slug] });
      qc.invalidateQueries({ queryKey: ["content-status", slug] });
    },
    onError: (err) => {
      setSavedNotice(null);
      setMutationErr(formatError(err));
    },
  });

  const validationErr = form ? validateForm(form) : null;

  function toggleLayer(path: string) {
    setHiddenFiles((prev) => ({ ...prev, [path]: !prev[path] }));
  }

  function selectZone(item: FlatZone) {
    setSelectedKey(item.key);
    setForm(zoneToForm(item));
    setPickCoords(false);
    setMutationErr(null);
    mapRef.current?.panTo([item.zone.z, item.zone.x]);
  }

  function startAddZone() {
    if (!canEdit || !data || data.files.length === 0) return;
    const preferred =
      data.files.find((f) => !hiddenFiles[f.path]) ?? data.files[0];
    setSelectedKey(null);
    setForm(newZoneForm(preferred, worldSize));
    setPickCoords(true);
    setMutationErr(null);
  }

  function submitSave(e: React.FormEvent) {
    e.preventDefault();
    if (!canEdit || !form || !data || validationErr) return;
    mutation.mutate({
      action: form.mode === "add" ? "add" : "update",
      file: form.file,
      group_index: form.groupIndex,
      zone_index: form.zoneIndex,
      name: form.name.trim(),
      x: Number(form.x),
      z: Number(form.z),
      r: Number(form.r),
      smin: Number(form.smin),
      smax: Number(form.smax),
      dmin: Number(form.dmin),
      dmax: Number(form.dmax),
      draft_rev: data.draft_rev,
    });
  }

  function submitDelete() {
    if (!canEdit || !form || form.mode !== "edit" || !data) return;
    mutation.mutate({
      action: "delete",
      file: form.file,
      group_index: form.groupIndex,
      zone_index: form.zoneIndex,
      name: form.name.trim(),
      x: Number(form.x) || 0,
      z: Number(form.z) || 0,
      r: Number(form.r) || 1,
      smin: Number(form.smin) || 0,
      smax: Number(form.smax) || 0,
      dmin: Number(form.dmin) || 0,
      dmax: Number(form.dmax) || 0,
      draft_rev: data.draft_rev,
    });
  }

  const activeFileObj = useMemo(() => {
    if (!data || !form) return null;
    return data.files.find((f) => f.path === form.file) ?? null;
  }, [data, form?.file]);

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1>Ambiente e Territórios</h1>
          <p className="muted">
            Visualize e edite zonas de infectados, lobos, ursos e fauna em <code>env/*_territories.xml</code>.
            Alterações ficam apenas no rascunho até a publicação.
          </p>
        </div>
        <div className="row">
          {canEdit && data && data.files.length > 0 && (
            <button type="button" className="btn primary" onClick={startAddZone}>
              + Nova zona
            </button>
          )}
          <Link to={`/content/${encodeURIComponent(slug)}/publish`} className="btn">
            Rascunho e publicação
          </Link>
        </div>
      </div>

      {territories.isLoading && <p className="muted">Carregando territórios…</p>}

      {territories.isError && (
        <div className="banner bad" role="alert">
          {formatError(territories.error)}
        </div>
      )}

      {savedNotice && (
        <div className="banner ok" role="status">
          <span>{savedNotice}</span>{" "}
          <Link to={`/content/${encodeURIComponent(slug)}/publish`}>
            Abrir Rascunho e publicação
          </Link>
        </div>
      )}

      {mutationErr && (
        <div className="banner bad" role="alert">
          {mutationErr}
        </div>
      )}

      {data && (
        <>
          <div className="cards">
            <div className="card">
              <div className="k">Mapa / WorldSize</div>
              <div className="v">{data.world || "desconhecido"}</div>
              <div className="muted">
                {data.world_size > 0 ? `${data.world_size} m (${data.world_size_source})` : "Tamanho padrão 15360 m"}
              </div>
            </div>
            <div className="card">
              <div className="k">Arquivos de território</div>
              <div className="v">{data.files.length}</div>
              <div className="muted">
                {data.has_env_config ? "cfgenvironment.xml presente" : "Sem cfgenvironment.xml"}
              </div>
            </div>
            <div className="card">
              <div className="k">Zonas mapeadas</div>
              <div className="v">{allZones.length}</div>
              <div className="muted">{visibleZones.length} visíveis com os filtros atuais</div>
            </div>
            <div className="card">
              <div className="k">Revisão do rascunho</div>
              <div className="v">#{data.draft_rev}</div>
              <div className="muted">{canEdit ? "Edição liberada (Admin+)" : "Somente leitura (Viewer)"}</div>
            </div>
          </div>

          {data.warnings.length > 0 && (
            <div className="banner warn" role="status">
              <strong>Avisos de ambiente:</strong>{" "}
              {data.warnings.join(" · ")}
            </div>
          )}

          {data.files.length === 0 ? (
            <div className="card">
              <p className="muted">
                Nenhum arquivo <code>env/*_territories.xml</code> foi encontrado nesta missão.
              </p>
            </div>
          ) : (
            <>
              <div className="card stack">
                <div className="row spread">
                  <strong>Camadas por arquivo / espécie</strong>
                  <input
                    type="search"
                    placeholder="Filtrar zona por nome ou arquivo…"
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                    aria-label="Filtrar zonas"
                    style={{ maxWidth: 280 }}
                  />
                </div>
                <div className="territories-layers" role="group" aria-label="Camadas de territórios">
                  {data.files.map((f) => {
                    const active = !hiddenFiles[f.path];
                    return (
                      <button
                        key={f.path}
                        type="button"
                        className={`territories-layer-chip ${active ? "active" : ""}`}
                        aria-pressed={active}
                        onClick={() => toggleLayer(f.path)}
                      >
                        <span className="territories-swatch" style={{ background: f.color_hex }} />
                        <span>{f.name}</span>
                        <span className="muted">({CATEGORY_LABEL[f.category]})</span>
                        <span className="badge">{f.zone_count}</span>
                        {f.in_draft && <span className="badge warn">rascunho</span>}
                      </button>
                    );
                  })}
                </div>
              </div>

              <div className="territories-layout">
                <div className="card stack">
                  <div className="row spread">
                    <strong>Mapa de territórios (CRS.Simple)</strong>
                    {canEdit && form && (
                      <button
                        type="button"
                        className={`btn sm ${pickCoords ? "primary" : ""}`}
                        aria-pressed={pickCoords}
                        onClick={() => setPickCoords((p) => !p)}
                      >
                        {pickCoords ? "Clique no mapa para definir X/Z…" : "Posicionar X/Z clicando no mapa"}
                      </button>
                    )}
                  </div>
                  <div
                    ref={mapHost}
                    className={`territories-map-box ${canEdit && pickCoords ? "picking" : ""}`}
                    aria-label="Mapa interativo de territórios"
                  />
                  <p className="muted" style={{ margin: 0, fontSize: 12 }}>
                    Coordenadas DayZ (metros): <code>X</code> = Leste/Oeste, <code>Z</code> = Sul/Norte,{" "}
                    <code>R</code> = raio do círculo em metros.
                  </p>
                </div>

                <div className="stack">
                  <div className="card stack">
                    <div className="row spread">
                      <strong>Zonas ({visibleZones.length})</strong>
                      <span className="muted" style={{ fontSize: 12 }}>Clique para inspecionar</span>
                    </div>
                    <div className="territories-zone-list">
                      {visibleZones.length === 0 ? (
                        <p className="muted">Nenhuma zona corresponde aos filtros.</p>
                      ) : (
                        visibleZones.map((item) => {
                          const active = item.key === selectedKey && form?.mode !== "add";
                          return (
                            <button
                              key={item.key}
                              type="button"
                              className={`territories-zone-btn ${active ? "active" : ""}`}
                              onClick={() => selectZone(item)}
                            >
                              <span className="row" style={{ gap: 8 }}>
                                <span className="territories-swatch" style={{ background: item.colorHex }} />
                                <span>
                                  <strong>{item.zone.name}</strong>
                                  <div className="muted" style={{ fontSize: 11 }}>
                                    {item.file.name} · x={item.zone.x} z={item.zone.z} r={item.zone.r}m
                                  </div>
                                </span>
                              </span>
                              <span className="badge">d:{item.zone.dmin}-{item.zone.dmax}</span>
                            </button>
                          );
                        })
                      )}
                    </div>
                  </div>

                  <div className="card stack">
                    <div className="row spread">
                      <strong>
                        {!form
                          ? "Detalhes da zona"
                          : form.mode === "add"
                            ? "Nova zona de território"
                            : `Editar zona: ${form.name}`}
                      </strong>
                      {form && (
                        <button
                          type="button"
                          className="btn sm"
                          onClick={() => {
                            setForm(null);
                            setSelectedKey(null);
                            setPickCoords(false);
                          }}
                        >
                          Fechar
                        </button>
                      )}
                    </div>

                    {!canEdit && (
                      <p className="muted" style={{ margin: 0, fontSize: 12 }}>
                        Modo somente leitura (perfil Viewer). Selecione uma zona para ver os atributos.
                      </p>
                    )}

                    {!form ? (
                      <p className="muted">
                        Selecione uma zona no mapa ou na lista acima
                        {canEdit ? ", ou clique em \"+ Nova zona\" para criar uma no rascunho." : "."}
                      </p>
                    ) : (
                      <form className="stack" onSubmit={submitSave}>
                        <label className="field">
                          <span>Arquivo</span>
                          <select
                            value={form.file}
                            disabled={!canEdit || form.mode === "edit"}
                            onChange={(e) =>
                              setForm((prev) =>
                                prev ? { ...prev, file: e.target.value, groupIndex: 0 } : prev,
                              )
                            }
                          >
                            {data.files.map((f) => (
                              <option key={f.path} value={f.path}>
                                {f.path} ({f.name})
                              </option>
                            ))}
                          </select>
                        </label>

                        {activeFileObj && activeFileObj.groups.length > 1 && (
                          <label className="field">
                            <span>Grupo &lt;territory&gt;</span>
                            <select
                              value={form.groupIndex}
                              disabled={!canEdit || form.mode === "edit"}
                              onChange={(e) =>
                                setForm((prev) =>
                                  prev ? { ...prev, groupIndex: Number(e.target.value) } : prev,
                                )
                              }
                            >
                              {activeFileObj.groups.map((g) => (
                                <option key={g.index} value={g.index}>
                                  Grupo #{g.index + 1} ({g.color_hex})
                                </option>
                              ))}
                            </select>
                          </label>
                        )}

                        <label className="field">
                          <span>Nome da zona</span>
                          <input
                            type="text"
                            value={form.name}
                            disabled={!canEdit}
                            onChange={(e) => setForm((prev) => (prev ? { ...prev, name: e.target.value } : prev))}
                          />
                        </label>

                        <div className="territories-grid-3">
                          <label className="field">
                            <span>X (m)</span>
                            <input
                              type="number"
                              step="any"
                              min={0}
                              value={form.x}
                              disabled={!canEdit}
                              onChange={(e) => setForm((prev) => (prev ? { ...prev, x: e.target.value } : prev))}
                            />
                          </label>
                          <label className="field">
                            <span>Z (m)</span>
                            <input
                              type="number"
                              step="any"
                              min={0}
                              value={form.z}
                              disabled={!canEdit}
                              onChange={(e) => setForm((prev) => (prev ? { ...prev, z: e.target.value } : prev))}
                            />
                          </label>
                          <label className="field">
                            <span>Raio r (m)</span>
                            <input
                              type="number"
                              step="any"
                              min={1}
                              value={form.r}
                              disabled={!canEdit}
                              onChange={(e) => setForm((prev) => (prev ? { ...prev, r: e.target.value } : prev))}
                            />
                          </label>
                        </div>

                        <div className="territories-grid-2">
                          <label className="field">
                            <span>smin (estático mín.)</span>
                            <input
                              type="number"
                              step={1}
                              min={0}
                              value={form.smin}
                              disabled={!canEdit}
                              onChange={(e) => setForm((prev) => (prev ? { ...prev, smin: e.target.value } : prev))}
                            />
                          </label>
                          <label className="field">
                            <span>smax (estático máx.)</span>
                            <input
                              type="number"
                              step={1}
                              min={0}
                              value={form.smax}
                              disabled={!canEdit}
                              onChange={(e) => setForm((prev) => (prev ? { ...prev, smax: e.target.value } : prev))}
                            />
                          </label>
                          <label className="field">
                            <span>dmin (dinâmico mín.)</span>
                            <input
                              type="number"
                              step={1}
                              min={0}
                              value={form.dmin}
                              disabled={!canEdit}
                              onChange={(e) => setForm((prev) => (prev ? { ...prev, dmin: e.target.value } : prev))}
                            />
                          </label>
                          <label className="field">
                            <span>dmax (dinâmico máx.)</span>
                            <input
                              type="number"
                              step={1}
                              min={0}
                              value={form.dmax}
                              disabled={!canEdit}
                              onChange={(e) => setForm((prev) => (prev ? { ...prev, dmax: e.target.value } : prev))}
                            />
                          </label>
                        </div>

                        {validationErr && (
                          <div className="banner bad" role="alert">
                            {validationErr}
                          </div>
                        )}

                        {canEdit && (
                          <div className="row spread">
                            <button
                              type="submit"
                              className="btn primary"
                              disabled={Boolean(validationErr) || mutation.isPending}
                            >
                              {mutation.isPending
                                ? "Salvando…"
                                : form.mode === "add"
                                  ? "Adicionar zona no rascunho"
                                  : "Salvar zona no rascunho"}
                            </button>
                            {form.mode === "edit" && (
                              <button
                                type="button"
                                className="btn danger"
                                disabled={mutation.isPending}
                                onClick={submitDelete}
                              >
                                Remover zona
                              </button>
                            )}
                          </div>
                        )}
                      </form>
                    )}
                  </div>
                </div>
              </div>
            </>
          )}
        </>
      )}
    </div>
  );
}
