import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError } from "./api";

export interface TreeNode {
  name: string;
  attrs: Array<[string, string]>;
  text?: string;
  line: number;
  children?: TreeNode[];
}

export interface XMLView {
  path: string;
  exists: boolean;
  in_draft: boolean;
  draft_rev: number;
  root: TreeNode | null;
  error?: string;
}

export interface Step {
  name: string;
  attr?: string;
  value?: string;
  index?: number;
}

export interface XMLOp {
  op: "set_attr" | "remove_attr" | "set_text" | "remove" | "append" | "insert_after";
  path: Step[];
  attr?: string;
  value?: string;
  text?: string;
  xml?: string;
}

export const attr = (n: TreeNode | undefined, name: string): string | undefined => n?.attrs.find(([k]) => k === name)?.[1];
export const kids = (n: TreeNode | undefined, name?: string): TreeNode[] => (n?.children ?? []).filter((c) => !name || c.name === name);
export const kid = (n: TreeNode | undefined, name: string): TreeNode | undefined => kids(n, name)[0];
export const num = (s: string | undefined): number => (s === undefined || s === "" ? NaN : Number(s));

/** Passo pelo atributo-chave (ex.: event name=X). */
export const byKey = (name: string, value: string, key = "name"): Step => ({ name, attr: key, value });
/** Passo pela posicao entre irmaos de mesmo nome. */
export const byIndex = (name: string, index: number): Step => ({ name, index });
/** Posicao de um filho entre os irmaos de mesmo nome. */
export const sameNameIndex = (parent: TreeNode, child: TreeNode) => kids(parent, child.name).indexOf(child);

export const escapeAttr = (s: string) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/"/g, "&quot;");

/** Le um arquivo XML da missao (com o rascunho por cima) e grava operacoes no rascunho. */
export function useXmlFile(slug: string, path: string) {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["content", slug, "xml", path],
    queryFn: () => api<XMLView>(`/v1/instances/${slug}/content/xml?path=${encodeURIComponent(path)}`),
    enabled: !!slug,
  });
  const edit = useMutation({
    mutationFn: (ops: XMLOp[]) => api<{ draft_rev: number }>(`/v1/instances/${slug}/content/xml`, { method: "POST", body: { path, draft_rev: q.data?.draft_rev ?? 0, ops } }),
    onSettled: () => {
      // o draft_rev mudou para todos os arquivos da instancia
      void qc.invalidateQueries({ queryKey: ["content", slug] });
    },
  });
  const error = (e: unknown) => (e instanceof ApiError ? e.message : e ? "falha de rede" : null);
  return { view: q.data, loading: q.isLoading, loadError: error(q.error), edit, editError: error(edit.error) };
}