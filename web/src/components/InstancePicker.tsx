import { useEffect } from "react";
import { useQuery } from "@tanstack/react-query";
import { api, type Instance } from "../api";

const STORE = "ord.instance"; // preferencia de interface (spec §12.4); nada de autorizacao depende dela

/** Seletor da instancia de trabalho da tela. Lembra a ultima escolha no localStorage. */
export function InstancePicker({ value, onChange }: { value: string; onChange: (id: string) => void }) {
  const q = useQuery({ queryKey: ["instances"], queryFn: () => api<Instance[]>("/v1/instances"), refetchInterval: 30_000 });
  const list = q.data ?? [];
  useEffect(() => {
    if (value || list.length === 0) return;
    const saved = localStorage.getItem(STORE);
    onChange(list.some((i) => i.id === saved) ? saved! : list[0].id);
  }, [value, list, onChange]);
  return (
    <label className="picker">
      <span>Instância</span>
      <select
        value={value}
        onChange={(e) => {
          localStorage.setItem(STORE, e.target.value);
          onChange(e.target.value);
        }}
      >
        {list.map((i) => (
          <option key={i.id} value={i.id}>
            {i.server_cfg.hostname || i.name} ({i.id})
          </option>
        ))}
      </select>
    </label>
  );
}