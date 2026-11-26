import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, type Instance } from "./api";
import { useDialogs } from "./components/Dialogs";

export type LifecycleOp = "start" | "stop" | "restart" | "deploy";

const verbs: Record<LifecycleOp, string> = { start: "Iniciar", stop: "Parar", restart: "Reiniciar", deploy: "Reimplantar" };
const notes: Record<LifecycleOp, string> = {
  start: "",
  stop: "Os jogadores recebem os avisos configurados antes do #shutdown.",
  restart: "Os jogadores recebem os avisos configurados; a instância volta sozinha.",
  deploy: "Repete o app_update validate do servidor (instância parada; job urgente na fila SteamCMD).",
};

/** Start/stop/restart/deploy com confirmacao e atualizacao do cache. */
export function useLifecycle(inst: Pick<Instance, "id" | "name">) {
  const qc = useQueryClient();
  const { confirm } = useDialogs();
  const m = useMutation({
    mutationFn: (op: LifecycleOp) => api<unknown>(`/v1/instances/${inst.id}/${op}`, { method: "POST" }),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: ["instances"] });
      void qc.invalidateQueries({ queryKey: ["instance", inst.id] });
      void qc.invalidateQueries({ queryKey: ["jobs"] });
    },
  });
  const run = async (op: LifecycleOp) => {
    if (op !== "start") {
      const ok = await confirm({ title: `${verbs[op]} ${inst.name}?`, message: notes[op], confirmLabel: verbs[op] });
      if (!ok) return;
    }
    m.mutate(op);
  };
  const error = m.error instanceof ApiError ? m.error.message : m.error ? "falha de rede" : null;
  return { run, pending: m.isPending, error };
}