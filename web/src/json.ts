import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, saveContentFile } from "./api";

export interface JSONView {
  path: string;
  exists: boolean;
  in_draft: boolean;
  draft_rev: number;
  content: string;
  error?: string;
  /** O rascunho vai ligar enableCfgGameplayFile na publicacao. */
  enable_gameplay: boolean;
}

export interface JSONOp {
  op: "set" | "add" | "remove" | "append";
  path: string[];
  key?: string;
  value?: string;
}

export type Json = null | boolean | number | string | Json[] | { [k: string]: Json };

/** Le o JSON; undefined quando malformado. */
export function parseJson(s: string | undefined): Json | undefined {
  if (s === undefined) return undefined;
  try {
    return JSON.parse(s) as Json;
  } catch {
    return undefined;
  }
}

export const isObj = (v: Json | undefined): v is { [k: string]: Json } => typeof v === "object" && v !== null && !Array.isArray(v);

/** Le um arquivo JSON da missao (rascunho por cima); grava por operacoes minimas ou o texto inteiro. */
export function useJsonFile(slug: string, path: string) {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["content", slug, "json", path],
    queryFn: () => api<JSONView>(`/v1/instances/${slug}/content/json?path=${encodeURIComponent(path)}`),
    enabled: !!slug && !!path,
  });
  const done = () => void qc.invalidateQueries({ queryKey: ["content", slug] });
  const edit = useMutation({
    mutationFn: (ops: JSONOp[]) => api<{ draft_rev: number }>(`/v1/instances/${slug}/content/json`, { method: "POST", body: { path, draft_rev: q.data?.draft_rev ?? 0, ops } }),
    onSettled: done,
  });
  const saveRaw = useMutation({
    mutationFn: (content: string) => saveContentFile(slug, path, content, q.data?.draft_rev ?? 0),
    onSettled: done,
  });
  const error = (e: unknown) => {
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
  return { view: q.data, loading: q.isLoading, loadError: error(q.error), edit, saveRaw, editError: error(edit.error) ?? error(saveRaw.error) };
}
