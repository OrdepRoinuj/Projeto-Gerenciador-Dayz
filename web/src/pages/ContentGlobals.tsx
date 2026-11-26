import { useState } from "react";
import { useParams } from "react-router";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { attr, byKey, kids, useXmlFile, type XMLOp } from "../xml";
import { FileHead } from "../components/FileHead";

// Descricao das variaveis conhecidas de db/globals.xml (spec §13.2).
const known: Record<string, string> = {
  AnimalMaxCount: "Máximo de animais vivos no mapa.",
  CleanupAvoidance: "Distância (m) de um jogador em que itens não são limpos.",
  CleanupLifetimeDeadAnimal: "Segundos até remover um animal morto.",
  CleanupLifetimeDeadInfected: "Segundos até remover um infectado morto.",
  CleanupLifetimeDeadPlayer: "Segundos até remover o corpo de um jogador.",
  CleanupLifetimeDefault: "Tempo de limpeza (s) de itens sem lifetime próprio.",
  CleanupLifetimeLimit: "Máximo de itens removidos por ciclo de limpeza.",
  CleanupLifetimeRuined: "Segundos até remover itens arruinados.",
  FlagRefreshFrequency: "Intervalo (s) para renovar a bandeira de um território.",
  FlagRefreshMaxDuration: "Tempo máximo (s) que a bandeira dura sem ser renovada.",
  FoodDecay: "1 liga a deterioração de comida.",
  IdleModeCountdown: "Segundos sem jogadores até a economia entrar em modo ocioso.",
  IdleModeStartup: "1 = a economia começa em modo ocioso até alguém entrar.",
  InitialSpawn: "Porcentagem do loot gerado na primeira subida.",
  LootDamageMax: "Dano máximo do loot gerado (0..1).",
  LootDamageMin: "Dano mínimo do loot gerado (0..1).",
  LootProxyPlacement: "1 = posiciona o loot nos pontos das construções.",
  LootSpawnAvoidance: "Distância (m) de um jogador em que loot não nasce.",
  RespawnAttempt: "Tentativas de reposição de loot por ciclo.",
  RespawnLimit: "Itens repostos por ciclo.",
  RespawnTypes: "Tipos repostos por ciclo.",
  RestartSpawn: "1 = regera o loot a cada restart.",
  SpawnInitial: "Itens gerados na subida.",
  TimeHopping: "Penalidade (s) por trocar de servidor.",
  TimeLogin: "Espera (s) ao entrar.",
  TimeLogout: "Espera (s) ao sair.",
  TimePenalty: "Tempo extra (s) de saída para quem sai logo depois de entrar.",
  WorldWetTempUpdate: "1 = atualiza umidade e temperatura do mundo.",
  ZombieMaxCount: "Máximo de infectados vivos no mapa.",
  ZoneSpawnDist: "Distância (m) do jogador que ativa as zonas de infectados.",
};

export function ContentGlobals() {
  const { slug = "" } = useParams();
  const { me } = useAuth();
  const canEdit = atLeast(roleFor(me, slug), "admin");
  const file = useXmlFile(slug, "db/globals.xml");
  return (
    <>
      <FileHead title="Globais" slug={slug} view={file.view} />
      {(file.loadError || file.view?.error) && <div className="card alert">{file.loadError ?? file.view?.error}</div>}
      {file.view?.root && <GlobalsForm key={file.view.draft_rev} vars={kids(file.view.root, "var")} canEdit={canEdit} file={file} />}
    </>
  );
}

function GlobalsForm({ vars, canEdit, file }: { vars: ReturnType<typeof kids>; canEdit: boolean; file: ReturnType<typeof useXmlFile> }) {
  const [vals, setVals] = useState<Record<string, string>>(() => Object.fromEntries(vars.map((v) => [attr(v, "name") ?? "", attr(v, "value") ?? ""])));
  const changed = vars.filter((v) => vals[attr(v, "name") ?? ""] !== (attr(v, "value") ?? ""));
  const invalid = (v: (typeof vars)[number]) => {
    const s = vals[attr(v, "name") ?? ""];
    return attr(v, "type") === "1" ? !/^-?\d+(\.\d+)?$/.test(s) : !/^-?\d+$/.test(s);
  };
  const save = () => {
    const ops: XMLOp[] = changed.map((v) => ({ op: "set_attr", path: [byKey("var", attr(v, "name") ?? "")], attr: "value", value: vals[attr(v, "name") ?? ""] }));
    if (ops.length) file.edit.mutate(ops);
  };
  return (
    <div className="card table-card">
      <table className="table">
        <thead>
          <tr>
            <th>Variável</th>
            <th>Tipo</th>
            <th>Valor</th>
            <th>Descrição</th>
          </tr>
        </thead>
        <tbody>
          {vars.map((v) => {
            const n = attr(v, "name") ?? "";
            const isChanged = vals[n] !== (attr(v, "value") ?? "");
            return (
              <tr key={n} className={isChanged ? "changed-row" : undefined}>
                <td className="mono small strong">{n}</td>
                <td className="small muted">{attr(v, "type") === "1" ? "decimal" : "inteiro"}</td>
                <td>
                  <input aria-label={n} className={invalid(v) ? "num-input invalid" : "num-input"} value={vals[n]} disabled={!canEdit || file.edit.isPending} onChange={(e) => setVals({ ...vals, [n]: e.target.value })} />
                </td>
                <td className="small">{known[n] ?? <span className="muted">variável desconhecida (mantida como está)</span>}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
      {canEdit && (
        <div className="inline-form pad">
          <button type="button" className="btn primary-btn" disabled={changed.length === 0 || changed.some(invalid) || file.edit.isPending} onClick={save}>
            Salvar {changed.length} alteração(ões) no rascunho
          </button>
          {file.editError && <span className="form-error">{file.editError}</span>}
          {file.edit.isSuccess && <span className="ok small">Salvo no rascunho.</span>}
        </div>
      )}
    </div>
  );
}
