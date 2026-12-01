import { useSyncExternalStore } from "react";

const listeners = new Set<() => void>();
let now = Date.now();
let timer: ReturnType<typeof setInterval> | null = null;

function subscribe(cb: () => void): () => void {
  if (listeners.size === 0) {
    now = Date.now();
    timer = setInterval(() => {
      now = Date.now();
      for (const listener of listeners) {
        listener();
      }
    }, 1000);
  }
  listeners.add(cb);
  return () => {
    listeners.delete(cb);
    if (listeners.size === 0 && timer !== null) {
      clearInterval(timer);
      timer = null;
    }
  };
}

function getSnapshot(): number {
  return now;
}

/**
 * Store externo de 1 s compartilhado entre folhas de relogio (CR-001 §12.9).
 * Mantem um unico setInterval(1000) no nivel de modulo, ativo apenas enquanto houver >= 1 assinante.
 */
export function useClockSecond(): number {
  return useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
}
