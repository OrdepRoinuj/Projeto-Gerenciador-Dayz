import { useEffect, useState } from "react";
import { useLocation } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { api, type Instance } from "./api";
import { locate } from "./nav";

const STORE = "ord.instance"; // a mesma preferencia do InstancePicker (spec §12.4)

/**
 * Instancia de trabalho do Editor: a da rota, senao a ultima usada (localStorage), senao a primeira.
 * Trocar de area mantem a instancia (spec §12.2).
 */
export function useContentSlug(): [string, (s: string) => void, Instance[]] {
  const location = useLocation();
  const q = useQuery({ queryKey: ["instances"], queryFn: () => api<Instance[]>("/v1/instances"), refetchInterval: 30_000 });
  const fromRoute = locate(location.pathname).slug;
  const [slug, setSlug] = useState<string>(() => fromRoute ?? localStorage.getItem(STORE) ?? "");
  useEffect(() => {
    if (fromRoute && fromRoute !== slug) setSlug(fromRoute);
  }, [fromRoute, slug]);
  useEffect(() => {
    const list = q.data ?? [];
    if (list.length && !list.some((i) => i.id === slug)) setSlug(list[0].id);
  }, [q.data, slug]);
  useEffect(() => {
    if (slug) localStorage.setItem(STORE, slug);
  }, [slug]);
  return [slug, setSlug, q.data ?? []];
}