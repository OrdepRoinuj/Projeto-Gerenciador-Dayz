import { useState, type FormEvent } from "react";
import { useNavigate, useParams } from "react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import { api, ApiError, type Instance, type Player } from "../api";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { hhmm } from "../format";
import { useDialogs } from "../components/Dialogs";
import { InstancePicker } from "../components/InstancePicker";
import { ServerConsole } from "../components/ServerConsole";
import { banCmd, kickCmd, sayCmd } from "../rconCmd";

const err = (e: unknown) => (e instanceof ApiError ? e.message : e ? "falha de rede" : null);

export function Rcon() {
  const { slug = "" } = useParams();
  const navigate = useNavigate();
  const { me } = useAuth();
  const role = roleFor(me, slug);
  const canMod = atLeast(role, "moderator");
  const inst = useQuery({ queryKey: ["instance", slug], queryFn: () => api<Instance>(`/v1/instances/${slug}`), enabled: !!slug });
  const running = inst.data?.runtime.status === "running";

  return (
    <>
      <header className="page-head">
        <div>
          <h1>RCon e Jogadores</h1>
          <p className="muted">Comandos BattlEye pelo RCon local (127.0.0.1), auditados (spec §3.5)</p>
        </div>
        <div className="head-actions">
          <InstancePicker value={slug} onChange={(v) => navigate(`/ops/rcon/${v}`, { replace: true })} />
        </div>
      </header>
      {slug && inst.data && !running && <div className="card notice">A instância não está rodando: RCon e lista de jogadores indisponíveis. O console abaixo permite consultar o último arquivo ou o histórico.</div>}
      {slug && (
        <div className="stack">
          {running && <Players id={slug} canMod={canMod} />}
          <ServerConsole instanceId={slug} canCommand={canMod} running={running} />
        </div>
      )}
    </>
  );
}

function Players({ id, canMod }: { id: string; canMod: boolean }) {
  const { confirm } = useDialogs();
  const q = useQuery({ queryKey: ["instance", id, "players"], queryFn: () => api<{ players: Player[]; at: number }>(`/v1/instances/${id}/players`), refetchInterval: 10_000 });
  const [say, setSay] = useState("");
  const rcon = useMutation({
    mutationFn: (command: string) => api<{ output: string }>(`/v1/instances/${id}/rcon`, { method: "POST", body: { command } }),
    onSuccess: () => void q.refetch(),
  });
  const kick = async (p: Player) => {
    const reason = await promptText(confirm, `Expulsar ${p.name}?`, "Motivo mostrado ao jogador");
    if (reason !== null) rcon.mutate(kickCmd(p.number, reason));
  };
  const ban = async (p: Player) => {
    const reason = await promptText(confirm, `Banir ${p.name}?`, "Motivo (o ban é por GUID; 0 minutos = permanente)");
    if (reason === null) return;
    const mins = await promptText(confirm, "Duração do ban", "Minutos (0 = permanente)", "60");
    if (mins === null || !/^\d+$/.test(mins)) return;
    rcon.mutate(banCmd(p.number, Number(mins), reason));
  };
  const submitSay = (e: FormEvent) => {
    e.preventDefault();
    const c = sayCmd(say);
    if (!c) return;
    rcon.mutate(c);
    setSay("");
  };
  const players = q.data?.players ?? [];
  return (
    <section className="card table-card span-2">
      <h2>
        Jogadores <span className="muted small">{q.data ? `${players.length} online · ${hhmm(q.data.at)}` : ""}</span>
      </h2>
      {q.isError && <p className="bad">{err(q.error)}</p>}
      <table className="table">
        <thead>
          <tr>
            <th>#</th>
            <th>Nome</th>
            <th>Ping</th>
            {canMod && <th>IP</th>}
            {canMod && <th>GUID</th>}
            <th aria-label="Ações" />
          </tr>
        </thead>
        <tbody>
          {players.map((p) => (
            <tr key={p.number}>
              <td className="mono">{p.number}</td>
              <td>
                {p.name} {p.lobby && <span className="chip">lobby</span>}
              </td>
              <td className="mono small">{p.ping < 0 ? "—" : p.ping}</td>
              {canMod && <td className="mono small">{p.ip}</td>}
              {canMod && (
                <td className="mono small" title={p.verified ? "GUID verificado" : "GUID não verificado"}>
                  {p.guid.slice(0, 12)}…{p.verified ? "" : " (?)"}
                </td>
              )}
              <td className="row-actions">
                {canMod && (
                  <>
                    <button type="button" className="btn" disabled={rcon.isPending} onClick={() => void kick(p)}>
                      Expulsar
                    </button>
                    <button type="button" className="btn danger" disabled={rcon.isPending} onClick={() => void ban(p)}>
                      Banir
                    </button>
                  </>
                )}
              </td>
            </tr>
          ))}
          {q.isSuccess && players.length === 0 && (
            <tr>
              <td colSpan={6} className="muted">
                Ninguém online.
              </td>
            </tr>
          )}
        </tbody>
      </table>
      {canMod && (
        <form className="inline-form pad" onSubmit={submitSay}>
          <input value={say} onChange={(e) => setSay(e.target.value)} placeholder="Mensagem para todos os jogadores" aria-label="Mensagem para todos" maxLength={200} />
          <button type="submit" className="btn primary-btn" disabled={rcon.isPending}>
            Enviar
          </button>
        </form>
      )}
      {err(rcon.error) && <p className="form-error">{err(rcon.error)}</p>}
    </section>
  );
}

/** Pergunta um texto usando o dialogo de confirmacao com campo livre. */
async function promptText(confirm: ReturnType<typeof useDialogs>["confirm"], title: string, label: string, initial = ""): Promise<string | null> {
  return confirm({ title, message: label, input: initial, confirmLabel: "OK" });
}