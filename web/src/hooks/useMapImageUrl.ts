import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { apiBlob } from "../api";

export function mapImageBlobQueryKey(map: string) {
  return ["map-image-blob", map] as const;
}

/**
 * Busca o Blob da imagem do mapa (cacheado no React Query sem armazenar `blob:` URL)
 * e gerencia o ciclo de vida do ObjectURL apenas para esta montagem do componente.
 */
export function useMapImageUrl(map: string | undefined, hasImage: boolean): string | null {
  const normalizedMap = map?.trim() ?? "";
  const enabled = hasImage && normalizedMap.length > 0;

  const query = useQuery({
    queryKey: mapImageBlobQueryKey(normalizedMap),
    queryFn: () => apiBlob(`/v1/maps/${encodeURIComponent(normalizedMap)}/image`),
    enabled,
    staleTime: Infinity,
    structuralSharing: false,
  });

  const blob = enabled && !query.isError ? (query.data ?? null) : null;
  const [entry, setEntry] = useState<{ map: string; blob: Blob; url: string } | null>(null);

  useEffect(() => {
    if (!blob || !enabled) {
      setEntry(null);
      return;
    }
    const url = URL.createObjectURL(blob);
    setEntry({ map: normalizedMap, blob, url });
    return () => {
      URL.revokeObjectURL(url);
    };
  }, [normalizedMap, enabled, blob]);

  return entry && entry.map === normalizedMap && entry.blob === blob ? entry.url : null;
}
