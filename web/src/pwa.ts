// Registro do Service Worker PWA (autoUpdate) com isolamento estrito para ADR-05, CR-004 e ADR-08:
// - Ativo apenas em build de producao (web/dist embutido no ordd.exe).
// - Nunca recarrega a pagina a forca durante uma sessao ativa para nao descartar o accessToken em memoria (CR-004).
// - Verifica atualizacoes em background ao retornar para a aba/app instalado (throttled).

const UPDATE_CHECK_INTERVAL_MS = 5 * 60 * 1000;

export function registerServiceWorker(): void {
  if (!import.meta.env.PROD) return;
  if (typeof window === "undefined" || !("serviceWorker" in navigator)) return;

  const register = () => {
    navigator.serviceWorker
      .register("/sw.js", { scope: "/", updateViaCache: "none" })
      .then((registration) => {
        let lastCheck = Date.now();
        const checkForUpdate = () => {
          if (document.visibilityState !== "visible") return;
          const now = Date.now();
          if (now - lastCheck < UPDATE_CHECK_INTERVAL_MS) return;
          lastCheck = now;
          void registration.update().catch(() => undefined);
        };
        document.addEventListener("visibilitychange", checkForUpdate);
      })
      .catch(() => {
        // Falha ao registrar SW nao bloqueia o uso do painel (ex.: contexto sem HTTPS ou policy restritiva).
      });
  };

  if (document.readyState === "complete") {
    register();
  } else {
    window.addEventListener("load", register, { once: true });
  }
}
