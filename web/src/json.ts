import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError } from "./api";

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
    mutationFn: (content: string) => api<{ draft_rev: number }>(`/v1/instances/${slug}/content/file?path=${encodeURIComponent(path)}`, { method: "PUT", body: { content, draft_rev: q.data?.draft_rev ?? 0 } }),
    onSettled: done,
  });
  const error = (e: unknown) => (e instanceof ApiError ? e.message : e ? "falha de rede" : null);
  return { view: q.data, loading: q.isLoading, loadError: error(q.error), edit, saveRaw, editError: error(edit.error) ?? error(saveRaw.error) };
}
