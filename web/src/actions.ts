import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, type Instance, type JobRef } from "./api";
import { useDialogs } from "./components/Dialogs";

export type LifecycleOp = "start" | "stop" | "restart" | "deploy";

const verbs: Record<LifecycleOp, string> = { start: "Iniciar", stop: "Parar", restart: "Reiniciar", deploy: "Reimplantar" };
const acceptedLabels: Record<LifecycleOp, string> = {
  start: "Início em andamento",
  stop: "Parada em andamento",
  restart: "Reinício em andamento",
  deploy: "Reimplantação enfileirada",
};
const notes: Record<LifecycleOp, string> = {
  start: "",
  stop: "Os jogadores recebem os avisos configurados antes do #shutdown.",
  restart: "Os jogadores recebem os avisos configurados; a instância volta sozinha.",
  deploy: "Repete o app_update validate do servidor (instância parada; job urgente na fila SteamCMD).",
};

/** Start/stop/restart/deploy (202 Accepted + job_id) com confirmacao e atualizacao do cache. */
export function useLifecycle(inst: Pick<Instance, "id" | "name">) {
  const qc = useQueryClient();
  const { confirm } = useDialogs();
  const [notice, setNotice] = useState<string | null>(null);
  const [lastJobId, setLastJobId] = useState<string | null>(null);
  const m = useMutation({
    mutationFn: (op: LifecycleOp) => api<JobRef>(`/v1/instances/${inst.id}/${op}`, { method: "POST" }),
    onMutate: () => {
      setNotice(null);
    },
    onSuccess: (res, op) => {
      const jobId = typeof res?.job_id === "string" && res.job_id ? res.job_id : null;
      setLastJobId(jobId);
      setNotice(jobId ? `${acceptedLabels[op]} (job ${jobId.slice(0, 10)}…).` : `${acceptedLabels[op]}.`);
    },
    onError: () => {
      setNotice(null);
    },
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
  const error =
    m.error instanceof ApiError
      ? m.error.status === 409
        ? `Operação já em andamento: ${m.error.message}`
        : m.error.message
      : m.error
        ? "falha de rede"
        : null;
  return { run, pending: m.isPending, error, notice, lastJobId };
}