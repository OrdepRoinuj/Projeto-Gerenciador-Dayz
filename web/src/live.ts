import { useEffect, useState } from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { getAccessToken, refresh, type Job } from "./api";

export interface LiveEvent {
  type: "hello" | "job" | "instance";
  job?: Job;
  instance?: string;
  status?: string;
}

/** Aplica um evento ao cache do TanStack Query. */
export function applyEvent(qc: QueryClient, e: LiveEvent) {
  if (e.type === "job" && e.job) {
    const job = e.job;
    if (job.queue === "steamcmd") {
      qc.setQueriesData<Job[]>({ queryKey: ["jobs"] }, (old) => {
        if (!old) return old;
        const i = old.findIndex((j) => j.id === job.id);
        if (i < 0) return [job, ...old];
        const next = old.slice();
        next[i] = job;
        return next;
      });
    } else if (job.queue === "instance") {
      // Jobs de ciclo de vida (start/stop/restart/apply_update) refletem mudancas imediatas na instancia.
      void qc.invalidateQueries({ queryKey: ["instances"] });
      if (job.instance_id) void qc.invalidateQueries({ queryKey: ["instance", job.instance_id] });
    }
    if (job.status !== "running" && job.status !== "queued") {
      // job terminou: relê a fila inteira (o polling nao roda enquanto chegam eventos) e o que
      // ele mexeu (instancia, deposito)
      void qc.invalidateQueries({ queryKey: ["jobs"] });
      void qc.invalidateQueries({ queryKey: ["instances"] });
      void qc.invalidateQueries({ queryKey: ["depot"] });
      if (job.instance_id) void qc.invalidateQueries({ queryKey: ["instance", job.instance_id] });
    }
  }
  if (e.type === "instance" && e.instance) {
    void qc.invalidateQueries({ queryKey: ["instances"] });
    void qc.invalidateQueries({ queryKey: ["instance", e.instance] });
  }
}

/**
 * Mantem o WebSocket /api/events aberto: autentica pela primeira mensagem e reconecta com espera
 * crescente. O servidor fecha quando o access token venceria; a reconexao renova o token.
 */
export function useLiveEvents(): boolean {
  const qc = useQueryClient();
  const [online, setOnline] = useState(false);
  useEffect(() => {
    let ws: WebSocket | null = null;
    let stopped = false;
    let delay = 1000;
    let timer: ReturnType<typeof setTimeout> | undefined;

    const connect = async () => {
      if (stopped) return;
      if (!getAccessToken() && !(await refresh({ notifyOnAuthFailure: true }))) {
        schedule();
        return;
      }
      const proto = location.protocol === "https:" ? "wss" : "ws";
      ws = new WebSocket(`${proto}://${location.host}/api/events`);
      ws.onopen = () => ws?.send(JSON.stringify({ type: "auth", token: getAccessToken() }));
      ws.onmessage = (m) => {
        const e = JSON.parse(String(m.data)) as LiveEvent;
        if (e.type === "hello") {
          setOnline(true);
          delay = 1000;
          void qc.invalidateQueries(); // pode ter perdido eventos enquanto estava desconectado
          return;
        }
        applyEvent(qc, e);
      };
      ws.onclose = (ev) => {
        setOnline(false);
        if (ev.code === 1008) void refresh({ notifyOnAuthFailure: true }); // token recusado ou vencido
        schedule();
      };
    };
    const schedule = () => {
      if (stopped) return;
      timer = setTimeout(connect, delay);
      delay = Math.min(delay * 2, 30_000);
    };
    void connect();
    return () => {
      stopped = true;
      clearTimeout(timer);
      ws?.close();
    };
  }, [qc]);
  return online;
}