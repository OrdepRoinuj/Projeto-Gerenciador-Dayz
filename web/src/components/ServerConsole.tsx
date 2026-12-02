import { useEffect, useMemo, useRef, useState, type FormEvent, type KeyboardEvent } from "react";
import { useQuery } from "@tanstack/react-query";
import { useVirtualizer } from "@tanstack/react-virtual";
import { api, apiText, getAccessToken, refresh, type LogFileInfo } from "../api";
import { hhmm } from "../format";
import { oneLine } from "../rconCmd";
import { useDialogs } from "./Dialogs";

const MAX_LINES = 2000;

type LiveSource = "interactive" | "rpt" | "script" | "adm" | "crash";
type FilterChip = "BOOTDIAG" | "ERROR" | "WARN" | "RCON" | "CHAT";

interface ConsoleLine {
  key: number;
  source: string;
  at: number;
  text: string;
  tone?: "ok" | "bad" | "warn" | "rcon" | "chat";
}

interface ServerMsg {
  type: "hello" | "line" | "rcon_result" | "dropped";
  can_command?: boolean;
  source?: string;
  at?: number;
  text?: string;
  id?: string;
  ok?: boolean;
  output?: string;
  error?: string;
  count?: number;
}

const LIVE_SOURCES: { id: LiveSource; label: string }[] = [
  { id: "interactive", label: "Console Interativo (RCon + RPT)" },
  { id: "rpt", label: "RPT (ao vivo)" },
  { id: "script", label: "Script (ao vivo)" },
  { id: "adm", label: "ADM (ao vivo)" },
  { id: "crash", label: "Crash (ao vivo)" },
];

const CHIPS: FilterChip[] = ["BOOTDIAG", "ERROR", "WARN", "RCON", "CHAT"];

const SHORTCUTS: { label: string; cmd: string; fillOnly?: boolean }[] = [
  { label: "players", cmd: "players" },
  { label: "say -1", cmd: "say -1 ", fillOnly: true },
  { label: "admins", cmd: "admins" },
  { label: "bans", cmd: "bans" },
  { label: "#monitor 1", cmd: "#monitor 1" },
  { label: "#lock", cmd: "#lock" },
  { label: "#unlock", cmd: "#unlock" },
];

function classifyTone(source: string, text: string): ConsoleLine["tone"] {
  if (source === "chat") return "chat";
  if (source === "rcon") return "rcon";
  const u = text.toUpperCase();
  if (u.includes("ERROR") || u.includes("FATAL") || u.includes("EXCEPTION")) return "bad";
  if (u.includes("WARN") || u.includes("BOOTDIAG")) return "warn";
  return undefined;
}

function matchesChip(line: ConsoleLine, chip: FilterChip): boolean {
  const u = line.text.toUpperCase();
  switch (chip) {
    case "BOOTDIAG":
      return u.includes("BOOTDIAG");
    case "ERROR":
      return u.includes("ERROR") || u.includes("FATAL") || u.includes("EXCEPTION") || line.tone === "bad";
    case "WARN":
      return u.includes("WARN");
    case "RCON":
      return line.source === "rcon" || line.source === "cmd";
    case "CHAT":
      return line.source === "chat";
  }
}

export interface ServerConsoleProps {
  instanceId: string;
  canCommand: boolean;
  running: boolean;
}

export function ServerConsole({ instanceId, canCommand, running }: ServerConsoleProps) {
  const { confirm } = useDialogs();
  const [liveSource, setLiveSource] = useState<LiveSource>("interactive");
  const [histFile, setHistFile] = useState<string>("");
  const [lines, setLines] = useState<ConsoleLine[]>([]);
  const [connected, setConnected] = useState(false);
  const [dropped, setDropped] = useState(0);
  const [activeChips, setActiveChips] = useState<FilterChip[]>([]);
  const [search, setSearch] = useState("");
  const [autoScroll, setAutoScroll] = useState(true);
  const [cmd, setCmd] = useState("");
  const [copied, setCopied] = useState(false);
  const [histErr, setHistErr] = useState<string | null>(null);

  const wsRef = useRef<WebSocket | null>(null);
  const seqRef = useRef(0);
  const cmdSeqRef = useRef(0);
  const historyRef = useRef<string[]>([]);
  const histIdxRef = useRef(-1);
  const inputRef = useRef<HTMLInputElement>(null);
  const scrollRef = useRef<HTMLDivElement>(null);

  const filesQ = useQuery({
    queryKey: ["instance", instanceId, "log-files"],
    queryFn: () => api<LogFileInfo[]>(`/v1/instances/${instanceId}/logs/files`),
    enabled: !!instanceId,
  });

  const appendLines = (incoming: Omit<ConsoleLine, "key">[]) => {
    if (incoming.length === 0) return;
    setLines((prev) => {
      const next = prev.concat(incoming.map((l) => ({ ...l, key: ++seqRef.current })));
      return next.length > MAX_LINES ? next.slice(next.length - MAX_LINES) : next;
    });
  };

  // Modo arquivo historico (somente leitura) vs stream ao vivo por WebSocket.
  useEffect(() => {
    if (!histFile) return;
    let cancelled = false;
    setConnected(false);
    setHistErr(null);
    setLines([]);
    void apiText(`/v1/instances/${instanceId}/logs?file=${encodeURIComponent(histFile)}&lines=${MAX_LINES}`)
      .then((text) => {
        if (cancelled) return;
        const now = Date.now();
        const raw = text.replace(/\r\n/g, "\n").split("\n");
        if (raw.length > 0 && raw[raw.length - 1] === "") raw.pop();
        appendLines(raw.map((t) => ({ source: "hist", at: now, text: t, tone: classifyTone("hist", t) })));
      })
      .catch(() => {
        if (!cancelled) setHistErr("Não foi possível carregar o arquivo histórico selecionado.");
      });
    return () => {
      cancelled = true;
    };
  }, [instanceId, histFile]);

  // Conexao WebSocket isolada dentro do componente (anti-flicker).
  useEffect(() => {
    if (histFile || !instanceId) return;
    let stopped = false;
    let delay = 1000;
    let timer: ReturnType<typeof setTimeout> | undefined;
    setLines([]);
    setDropped(0);

    const connect = async () => {
      if (stopped) return;
      if (!getAccessToken() && !(await refresh({ notifyOnAuthFailure: true }))) {
        schedule();
        return;
      }
      const proto = location.protocol === "https:" ? "wss" : "ws";
      const ws = new WebSocket(`${proto}://${location.host}/api/instances/${encodeURIComponent(instanceId)}/console/ws`);
      wsRef.current = ws;
      ws.onopen = () => {
        ws.send(JSON.stringify({ type: "auth", token: getAccessToken(), source: liveSource }));
      };
      ws.onmessage = (ev) => {
        let msg: ServerMsg;
        try {
          msg = JSON.parse(String(ev.data)) as ServerMsg;
        } catch {
          return;
        }
        switch (msg.type) {
          case "hello":
            setConnected(true);
            delay = 1000;
            break;
          case "line": {
            const src = msg.source ?? "rpt";
            const text = msg.text ?? "";
            appendLines([{ source: src, at: msg.at ?? Date.now(), text, tone: classifyTone(src, text) }]);
            break;
          }
          case "rcon_result": {
            const at = Date.now();
            if (msg.ok) {
              const out = (msg.output ?? "").trim();
              appendLines([{ source: "rcon", at, text: out || "(sem resposta)", tone: "ok" }]);
            } else {
              appendLines([{ source: "rcon", at, text: `ERRO: ${msg.error ?? "comando recusado"}`, tone: "bad" }]);
            }
            break;
          }
          case "dropped":
            setDropped((d) => d + (msg.count ?? 1));
            break;
        }
      };
      ws.onclose = (ev) => {
        if (wsRef.current === ws) wsRef.current = null;
        setConnected(false);
        if (ev.code === 1008) void refresh({ notifyOnAuthFailure: true });
        schedule();
      };
    };

    const schedule = () => {
      if (stopped) return;
      timer = setTimeout(() => void connect(), delay);
      delay = Math.min(delay * 2, 15_000);
    };

    void connect();
    return () => {
      stopped = true;
      clearTimeout(timer);
      const ws = wsRef.current;
      wsRef.current = null;
      ws?.close();
    };
  }, [instanceId, liveSource, histFile]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return lines.filter((l) => {
      if (activeChips.length > 0 && !activeChips.some((c) => matchesChip(l, c))) return false;
      if (q && !l.text.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [lines, activeChips, search]);

  const virtualizer = useVirtualizer({
    count: filtered.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => 22,
    overscan: 20,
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

  const toggleChip = (chip: FilterChip) => {
    setActiveChips((prev) => (prev.includes(chip) ? prev.filter((c) => c !== chip) : [...prev, chip]));
  };

  const sendCommand = async (raw: string) => {
    const c = oneLine(raw);
    if (!c) return;
    const low = c.toLowerCase();
    if (low === "#lock" || low === "#shutdown" || low.startsWith("#lock ") || low.startsWith("#shutdown ")) {
      const ok = await confirm({
        title: `Executar "${c}"?`,
        message: low.startsWith("#shutdown")
          ? "Este comando inicia o desligamento imediato do servidor DayZ via BattlEye RCon."
          : "Este comando bloqueia novas conexões de jogadores na instância.",
        danger: low.startsWith("#shutdown"),
        confirmLabel: "Executar",
      });
      if (!ok) return;
    }
    const ws = wsRef.current;
    if (!ws || ws.readyState !== WebSocket.OPEN) {
      appendLines([{ source: "rcon", at: Date.now(), text: "ERRO: console WebSocket desconectado", tone: "bad" }]);
      return;
    }
    const id = `cmd-${++cmdSeqRef.current}`;
    historyRef.current = [c, ...historyRef.current.filter((h) => h !== c)].slice(0, 50);
    histIdxRef.current = -1;
    appendLines([{ source: "cmd", at: Date.now(), text: `> ${c}`, tone: "ok" }]);
    ws.send(JSON.stringify({ type: "rcon", id, command: c }));
  };

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    const val = cmd;
    setCmd("");
    void sendCommand(val);
  };

  const handleKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    const hist = historyRef.current;
    if (hist.length === 0) return;
    if (e.key === "ArrowUp") {
      e.preventDefault();
      const next = Math.min(hist.length - 1, histIdxRef.current + 1);
      histIdxRef.current = next;
      setCmd(hist[next]);
    } else if (e.key === "ArrowDown") {
      e.preventDefault();
      const next = histIdxRef.current - 1;
      histIdxRef.current = next;
      setCmd(next >= 0 ? hist[next] : "");
    }
  };

  const exportText = () => filtered.map((l) => `[${hhmm(l.at)}] [${l.source}] ${l.text}`).join("\n");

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
    a.download = `${instanceId}-${histFile || liveSource}.txt`;
    a.click();
    URL.revokeObjectURL(url);
  };

  return (
    <section className="card stack server-console">
      <div className="console-toolbar">
        <div className="console-sources">
          <select
            aria-label="Fonte ao vivo"
            value={histFile ? "" : liveSource}
            onChange={(e) => {
              setHistFile("");
              setLiveSource(e.target.value as LiveSource);
            }}
          >
            {LIVE_SOURCES.map((s) => (
              <option key={s.id} value={s.id}>
                {s.label}
              </option>
            ))}
          </select>

          <select
            aria-label="Arquivo histórico (somente leitura)"
            value={histFile}
            onChange={(e) => setHistFile(e.target.value)}
          >
            <option value="">Histórico (somente leitura)…</option>
            {(filesQ.data ?? []).map((f) => (
              <option key={f.name} value={f.name}>
                {f.name} ({Math.max(1, Math.round(f.size / 1024))} KB)
              </option>
            ))}
          </select>

          <span className={`badge ${histFile ? "muted" : connected ? "ok" : "warn"}`}>
            <span className="dot" /> {histFile ? "histórico" : connected ? "ao vivo" : "reconectando"}
          </span>

          {dropped > 0 && (
            <span className="chip warn" title="Linhas descartadas por backpressure">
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
            aria-label="Filtrar linhas do console"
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
          <button type="button" className="btn" onClick={() => setLines([])}>
            Limpar
          </button>
        </div>
      </div>

      <div className="console-chips" role="group" aria-label="Filtros rápidos">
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

      {histErr && <p className="bad small">{histErr}</p>}

      <div className="console-viewport mono" ref={scrollRef} onScroll={handleScroll} aria-live="polite">
        {filtered.length === 0 ? (
          <div className="muted small" style={{ padding: "0.75rem" }}>
            {histFile ? "Nenhuma linha encontrada neste arquivo." : "Aguardando linhas do servidor…"}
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
                  <span className="console-src">[{l.source}]</span> {l.text}
                </div>
              );
            })}
          </div>
        )}
      </div>

      {canCommand && !histFile && (
        <div className="console-cmd-area">
          <div className="console-shortcuts" role="group" aria-label="Atalhos RCon">
            {SHORTCUTS.map((s) => (
              <button
                key={s.label}
                type="button"
                className="chip"
                disabled={!running || !connected}
                onClick={() => {
                  if (s.fillOnly) {
                    setCmd(s.cmd);
                    inputRef.current?.focus();
                  } else {
                    void sendCommand(s.cmd);
                  }
                }}
              >
                {s.label}
              </button>
            ))}
          </div>
          <form className="inline-form" onSubmit={handleSubmit}>
            <input
              ref={inputRef}
              value={cmd}
              onChange={(e) => setCmd(e.target.value)}
              onKeyDown={handleKeyDown}
              disabled={!running || !connected}
              placeholder={running ? "Comando RCon (ex.: players, say -1 aviso, #lock) — ↑/↓ histórico" : "Instância parada: envio RCon indisponível"}
              aria-label="Comando RCon"
              maxLength={512}
            />
            <button type="submit" className="btn primary-btn" disabled={!running || !connected || !cmd.trim()}>
              Enviar
            </button>
          </form>
        </div>
      )}
    </section>
  );
}
