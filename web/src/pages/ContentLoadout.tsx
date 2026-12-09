import { useState } from "react";
import { useParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, saveContentFile } from "../api";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { parseJson, useJsonFile } from "../json";
import { initEquips, loadoutTemplate, presetFiles, registerOp, summarize, unregisterOp } from "../loadout";
import { FileHead } from "../components/FileHead";
import { RawJson } from "./ContentGameplay";

const errText = (e: unknown) => {
  if (!e) return null;
  if (e instanceof ApiError) {
    if (e.status === 401 || e.status === 403) return `Acesso restrito (${e.status}): ${e.message}`;
    if (e.status === 409 || e.status === 412) return `Conflito / revisão desatualizada (${e.status}): ${e.message}`;
    if (e.status === 413) return `Arquivo acima do limite permitido (413): ${e.message}`;
    if (e.status === 429) return `Limite de uploads simultâneos atingido (429): ${e.message}`;
    if (e.status === 0 || e.status >= 500) return `Serviço indisponível (${e.status || "rede"}): ${e.message}`;
    return e.message;
  }
  return "Serviço indisponível ou falha de rede.";
};

export function ContentLoadout() {
  const { slug = "" } = useParams();
  const { me } = useAuth();
  const canEdit = atLeast(roleFor(me, slug), "admin");
  const gameplay = useJsonFile(slug, "cfggameplay.json");
  const doc = parseJson(gameplay.view?.content);
  const files = presetFiles(doc);
  const [selected, setSelected] = useState<string | null>(null);
  const current = selected && files.includes(selected) ? selected : (files[0] ?? null);

  const init = useQuery({
    queryKey: ["content", slug, "file", "init.c"],
    queryFn: () => api<{ content: string; exists: boolean }>(`/v1/instances/${slug}/content/file?path=init.c`),
    enabled: !!slug,
    retry: false,
  });
  const equips = !!init.data?.content && initEquips(init.data.content);

  return (
    <>
      <FileHead title="Loadout de spawn" slug={slug} view={gameplay.view} />
      {gameplay.loadError && <div className="card alert">{gameplay.loadError}</div>}
      {equips && (
        <div className="card notice warn-card">
          <strong>O init.c também equipa o jogador.</strong> A função <span className="mono">StartingEquipSetup</span> do init.c cria itens no personagem: eles se somam aos loadouts abaixo (ou o script pode trocar o que o loadout deu). Para usar só os loadouts, comente
          os itens dessa função no init.c.
        </div>
      )}
      {gameplay.view && !gameplay.view.exists && <div className="card notice">Loadouts de spawn ficam registrados no cfggameplay.json, que esta missão não tem.</div>}
      {gameplay.view?.exists && doc === undefined && <div className="card alert">O cfggameplay.json está malformado: corrija na tela Gameplay.</div>}
      {gameplay.view?.exists && doc !== undefined && (
        <div className="stack">
          <div className="card stack">
            <h2>Arquivos registrados</h2>
            <p className="small muted">
              Lista <span className="mono">PlayerData.spawnGearPresetFiles</span> do cfggameplay.json. Cada arquivo é um loadout; o servidor sorteia um pelo <span className="mono">spawnWeight</span>.
            </p>
            {files.length === 0 && <p className="muted">Nenhum loadout registrado: os jogadores nascem com o equipamento do init.c.</p>}
            <div className="inline-form">
              {files.map((f) => (
                <button key={f} type="button" className={f === current ? "btn primary-btn" : "btn"} onClick={() => setSelected(f)}>
                  <span className="mono">{f}</span>
                </button>
              ))}
            </div>
            {canEdit && <NewLoadout slug={slug} gameplay={gameplay} onCreated={setSelected} />}
          </div>
          {current && <LoadoutFile key={current} slug={slug} path={current} canEdit={canEdit} onUnregister={() => gameplay.edit.mutate([unregisterOp(doc, current)])} />}
          {gameplay.editError && <span className="form-error">{gameplay.editError}</span>}
        </div>
      )}
    </>
  );
}

function NewLoadout({ slug, gameplay, onCreated }: { slug: string; gameplay: ReturnType<typeof useJsonFile>; onCreated: (p: string) => void }) {
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const safe = name
    .normalize("NFD")
    .replace(/[̀-ͯ]/g, "")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "_")
    .replace(/^_|_$/g, "");
  const path = `custom/loadout_${safe}.json`;
  const exists = presetFiles(parseJson(gameplay.view?.content)).includes(path);
  const create = useMutation({
    mutationFn: async () => {
      const r1 = await saveContentFile(slug, path, loadoutTemplate(name.trim()), gameplay.view?.draft_rev ?? 0);
      const op = registerOp(parseJson(gameplay.view?.content), path);
      if (op) await api(`/v1/instances/${slug}/content/json`, { method: "POST", body: { path: "cfggameplay.json", draft_rev: r1.draft_rev, ops: [op] } });
    },
    onSuccess: () => {
      setName("");
      onCreated(path);
    },
    onSettled: () => void qc.invalidateQueries({ queryKey: ["content", slug] }),
  });
  return (
    <div className="inline-form">
      <label className="inline-label">
        Novo loadout
        <input aria-label="Nome do novo loadout" className="text-input" placeholder="nome (ex.: Padrão)" value={name} onChange={(e) => setName(e.target.value)} />
      </label>
      {safe && <span className="mono small muted">{path}</span>}
      <button type="button" className="btn" disabled={!safe || exists || create.isPending} onClick={() => create.mutate()}>
        Criar a partir do modelo
      </button>
      {exists && <span className="form-error">já existe</span>}
      {errText(create.error) && <span className="form-error">{errText(create.error)}</span>}
    </div>
  );
}

function LoadoutFile({ slug, path, canEdit, onUnregister }: { slug: string; path: string; canEdit: boolean; onUnregister: () => void }) {
  const file = useJsonFile(slug, path);
  const v = file.view;
  const s = summarize(parseJson(v?.content));
  return (
    <div className="card stack">
      <div className="inline-form">
        <h2 className="grow">
          <span className="mono">{path}</span> {v?.in_draft && <span className="chip draft-chip">no rascunho</span>}
        </h2>
        {canEdit && (
          <button type="button" className="btn" onClick={onUnregister}>
            Tirar da lista
          </button>
        )}
      </div>
      {file.loadError && <div className="alert">{file.loadError}</div>}
      {v && !v.exists && <div className="alert">O arquivo registrado não existe na missão: crie-o ou tire-o da lista.</div>}
      {s && (
        <div className="detail-grid">
          <div>
            <div className="strong">{s.name}</div>
            <div className="small muted">
              peso {s.weight} · {s.characters} personagem(ns)
            </div>
          </div>
          <div className="small">
            {s.slots.map((x) => (
              <div key={x.slot}>
                <span className="muted">{x.slot}:</span> <span className="mono">{x.items.join(" | ") || "—"}</span>
              </div>
            ))}
            {s.cargo.length > 0 && (
              <div>
                <span className="muted">inventário:</span> <span className="mono">{s.cargo.join(", ")}</span>
              </div>
            )}
          </div>
        </div>
      )}
      {v?.exists && <RawJson key={v.draft_rev} content={v.content} parseError={v.error} canEdit={canEdit} file={file} />}
    </div>
  );
}
