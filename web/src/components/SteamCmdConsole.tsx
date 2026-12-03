import { useEffect, useMemo, useRef, useState } from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import { getAccessToken, refresh, steamcmdConsoleWsUrl, type SteamCmdStreamMsg } from "../api";
import { hhmm } from "../format";

const MAX_LINES = 2000;

type ConnState = "connecting" | "connected" | "reconnecting" | "restricted" | "error";
type KindChip = "CMD" | "STDOUT" | "PROGRESS" | "STATUS" | "ERROR";

interface StreamLine {
  key: number;
  at: number;
  kind: "cmd" | "stdout" | "status" | "error";
  operation?: string;
  jobId?: string;
  text: string;
  progress?: number;
  tone?: "ok" | "bad" | "warn" | "rcon";
}

const CHIPS: KindChip[] = ["CMD", "STDOUT", "PROGRESS", "STATUS", "ERROR"];

function classifyTone(kind: StreamLine["kind"], text: string): StreamLine["tone"] {
  if (kind === "cmd") return "rcon";
  if (kind === "error") return "bad";
  if (kind === "status") return "ok";
  const u = text.toUpperCase();
  if (u.includes("ERROR") || u.includes("FAILED") || u.includes("FATAL")) return "bad";
  if (u.includes("WARN") || u.includes("TIMEOUT")) return "warn";
  return undefined;
}

function matchesChip(line: StreamLine, chip: KindChip): boolean {
  switch (chip) {
    case "CMD":
      return line.kind === "cmd";
    case "STDOUT":
      return line.kind === "stdout";
    case "PROGRESS":
      return line.progress !== undefined;
    case "STATUS":
      return line.kind === "status";
    case "ERROR":
      return line.kind === "error" || line.tone === "bad";
  }
}

function badgeForState(state: ConnState): { cls: string; label: string } {
  switch (state) {
    case "connected":
      return { cls: "badge ok", label: "ao vivo" };
    case "connecting":
      return { cls: "badge", label: "conectando…" };
    case "reconnecting":
      return { cls: "badge warn", label: "reconectando" };
    case "restricted":
      return { cls: "badge warn", label: "acesso restrito" };
    case "error":
      return { cls: "badge bad", label: "sem resposta" };
  }
}

export function SteamCmdConsole() {
  const [lines, setLines] = useState<StreamLine[]>([]);
  const [connState, setConnState] = useState<ConnState>("connecting");
  const [dropped, setDropped] = useState(0);
  const [activeChips, setActiveChips] = useState<KindChip[]>([]);
  const [search, setSearch] = useState("");
  const [autoScroll, setAutoScroll] = useState(true);
  const [copied, setCopied] = useState(false);

  const wsRef = useRef<WebSocket | null>(null);
  const seqRef = useRef(0);
  const scrollRef = useRef<HTMLDivElement>(null);

  const appendLines = (incoming: Omit<StreamLine, "key">[]) => {
    if (incoming.length === 0) return;
    setLines((prev) => {
      const next = prev.concat(incoming.map((l) => ({ ...l, key: ++seqRef.current })));
      return next.length > MAX_LINES ? next.slice(next.length - MAX_LINES) : next;
    });
  };

  useEffect(() => {
    let stopped = false;
    let delay = 1000;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let hadConnected = false;

    const schedule = () => {
      if (stopped) return;
      timer = setTimeout(() => void connect(), delay);
      delay = Math.min(delay * 2, 15_000);
    };

    const connect = async () => {
      if (stopped) return;
      setConnState((cur) => (cur === "connected" ? "connected" : hadConnected ? "reconnecting" : "connecting"));
      if (!getAccessToken()) {
        const ok = await refresh({ notifyOnAuthFailure: true });
        if (stopped) return;
        if (!ok) {
          setConnState("restricted");
          schedule();
          return;
        }
      }
      let ws: WebSocket;
      try {
        ws = new WebSocket(steamcmdConsoleWsUrl());
      } catch {
        setConnState("error");
        schedule();
        return;
      }
      wsRef.current = ws;

      ws.onopen = () => {
        ws.send(JSON.stringify({ type: "auth", token: getAccessToken() }));
      };

      ws.onmessage = (ev) => {
        let msg: SteamCmdStreamMsg;
        try {
          msg = JSON.parse(String(ev.data)) as SteamCmdStreamMsg;
        } catch {
          return;
        }
        switch (msg.type) {
          case "hello":
            hadConnected = true;
            setConnState("connected");
            delay = 1000;
            break;
          case "event": {
            const rawKind = msg.kind;
            const kind: StreamLine["kind"] =
              rawKind === "cmd" || rawKind === "status" || rawKind === "error" ? rawKind : "stdout";
            const text = msg.text ?? "";
            appendLines([
              {
                at: msg.at ?? Date.now(),
                kind,
                operation: msg.operation,
                jobId: msg.job_id,
                text,
                progress: typeof msg.progress === "number" ? msg.progress : undefined,
                tone: classifyTone(kind, text),
              },
            ]);
            break;
          }
          case "dropped":
            setDropped((d) => d + (msg.count ?? 1));
            break;
          case "error":
            appendLines([
              {
                at: msg.at ?? Date.now(),
                kind: "error",
                text: msg.error ?? "erro no stream do SteamCMD",
                tone: "bad",
              },
            ]);
            break;
        }
      };

      ws.onerror = () => {
        if (stopped) return;
        setConnState((cur) => (cur === "restricted" ? cur : hadConnected ? "reconnecting" : "error"));
      };

      ws.onclose = (ev) => {
        if (wsRef.current === ws) wsRef.current = null;
        if (stopped) return;
        if (ev.code === 1008) {
          const reason = (ev.reason ?? "").toLowerCase();
          if (reason.includes("permiss")) {
            setConnState("restricted");
            return;
          }
          void refresh({ notifyOnAuthFailure: true }).then((ok) => {
            if (stopped) return;
            if (ok) {
              setConnState("reconnecting");
              schedule();
            } else {
              setConnState("restricted");
            }
          });
          return;
        }
        setConnState(hadConnected ? "reconnecting" : "error");
        schedule();
      };
    };

    void connect();
    return () => {
      stopped = true;
      clearTimeout(timer);
      const ws = wsRef.current;
      wsRef.current = null;
      ws?.close();
    };
  }, []);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return lines.filter((l) => {
      if (activeChips.length > 0 && !activeChips.some((c) => matchesChip(l, c))) return false;
      if (q) {
        const hay = `${l.kind} ${l.operation ?? ""} ${l.jobId ?? ""} ${l.text}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [lines, activeChips, search]);

  const virtualizer = useVirtualizer({
    count: filtered.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => 22,
    overscan: 20,
    initialRect: { width: 800, height: 420 },
  });

  useEffect(() => {
    if (autoScroll && filtered.length > 0) {
      virtualizer.scrollToIndex(filtered.length - 1, { align: "end" });
    }
  }, [autoScroll, filtered.length, virtualizer]);

  const handleScroll = () => {
    const el = scrollRef.current;
    if (!el) return;
    const nearBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 48;
    if (!nearBottom && autoScroll) setAutoScroll(false);
    if (nearBottom && !autoScroll) setAutoScroll(true);
  };

  const toggleChip = (chip: KindChip) => {
    setActiveChips((prev) => (prev.includes(chip) ? prev.filter((c) => c !== chip) : [...prev, chip]));
  };

  const formatExportLine = (l: StreamLine) => {
    const op = l.operation ? `[${l.operation}] ` : "";
    const pct = l.progress !== undefined ? `(${l.progress.toFixed(1)}%) ` : "";
    return `[${hhmm(l.at)}] [${l.kind}] ${op}${pct}${l.text}`;
  };

  const exportText = () => filtered.map(formatExportLine).join("\n");

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(exportText());
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      /* clipboard indisponivel */
    }
  };

  const handleDownload = () => {
    const blob = new Blob([exportText()], { type: "text/plain;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = "steamcmd-console.txt";
    a.click();
    URL.revokeObjectURL(url);
  };

  const handleClear = () => {
    setLines([]);
    setDropped(0);
  };

  const badge = badgeForState(connState);

  return (
    <section className="card stack server-console" aria-label="Console SteamCMD">
      <div className="console-toolbar">
        <div className="console-sources">
          <h2>Console SteamCMD (ao vivo)</h2>
          <span className={badge.cls} role="status">
            <span className="dot" /> {badge.label}
          </span>
          <span className="chip">somente leitura</span>
          {dropped > 0 && (
            <span className="chip warn" title="Eventos descartados por backpressure">
              dropped: {dropped}
            </span>
          )}
        </div>

        <div className="console-actions">
          <input
            type="search"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Filtrar linhas…"
            aria-label="Filtrar linhas do console SteamCMD"
          />
          <button type="button" className="btn" onClick={() => setAutoScroll((v) => !v)}>
            {autoScroll ? "Auto-scroll: ON" : "Auto-scroll: OFF"}
          </button>
          <button type="button" className="btn" onClick={() => void handleCopy()}>
            {copied ? "Copiado!" : "Copiar"}
          </button>
          <button type="button" className="btn" onClick={handleDownload}>
            Baixar trecho
          </button>
          <button type="button" className="btn" onClick={handleClear}>
            Limpar
          </button>
        </div>
      </div>

      <div className="console-chips" role="group" aria-label="Filtros por tipo">
        {CHIPS.map((c) => (
          <button
            key={c}
            type="button"
            className={activeChips.includes(c) ? "chip active" : "chip"}
            onClick={() => toggleChip(c)}
          >
            {c}
          </button>
        ))}
        <span className="muted small mono" style={{ marginLeft: "auto" }}>
          {filtered.length} / {lines.length} linhas
        </span>
      </div>

      {connState === "restricted" && (
        <div className="card restricted-banner" role="alert">
          <strong>Acesso restrito ao console SteamCMD</strong>
          <p className="muted small">
            O daemon está acessível, mas sua sessão expirou ou sua conta não possui permissão para acompanhar o stream.
          </p>
        </div>
      )}

      <div className="console-viewport mono" ref={scrollRef} onScroll={handleScroll} aria-live="polite">
        {filtered.length === 0 ? (
          <div className="muted small" style={{ padding: "0.75rem" }}>
            {lines.length === 0
              ? "Aguardando comandos e saídas sanitizadas do SteamCMD…"
              : "Nenhuma linha corresponde aos filtros ativos."}
          </div>
        ) : (
          <div style={{ height: `${virtualizer.getTotalSize()}px`, position: "relative", width: "100%" }}>
            {virtualizer.getVirtualItems().map((item) => {
              const l = filtered[item.index];
              return (
                <div
                  key={l.key}
                  className={`console-line ${l.tone ?? ""}`}
                  style={{
                    position: "absolute",
                    top: 0,
                    left: 0,
                    width: "100%",
                    transform: `translateY(${item.start}px)`,
                  }}
                >
                  <span className="muted">[{hhmm(l.at)}]</span>{" "}
                  <span className="console-src">
                    [{l.kind}
                    {l.operation ? `:${l.operation}` : ""}]
                  </span>{" "}
                  {l.progress !== undefined && <span className="chip">{l.progress.toFixed(1)}%</span>}{" "}
                  {l.text}
                </div>
              );
            })}
          </div>
        )}
      </div>
    </section>
  );
}
