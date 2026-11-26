import { createContext, useCallback, useContext, useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { ApiError } from "../api";

interface Ask {
  title: string;
  message: string;
  /** Texto que o operador precisa digitar (confirmacao com o slug, spec §6.1). */
  typed?: string;
  /** Pede o codigo TOTP. */
  otp?: boolean;
  /** Campo de texto livre com este valor inicial (a mensagem vira o rotulo). */
  input?: string;
  confirmLabel?: string;
  danger?: boolean;
}

interface DialogsApi {
  confirm: (a: Ask) => Promise<string | null>;
  /** Roda fn; se a API pedir MFA, pergunta o codigo TOTP e repete com ele. */
  withOTP: <T>(fn: (otp?: string) => Promise<T>) => Promise<T>;
}

const Ctx = createContext<DialogsApi | null>(null);

export function DialogsProvider({ children }: { children: ReactNode }) {
  const [ask, setAsk] = useState<(Ask & { resolve: (v: string | null) => void }) | null>(null);

  const confirm = useCallback((a: Ask) => new Promise<string | null>((resolve) => setAsk({ ...a, resolve })), []);

  const withOTP = useCallback(
    async <T,>(fn: (otp?: string) => Promise<T>): Promise<T> => {
      try {
        return await fn();
      } catch (err) {
        if (!(err instanceof ApiError) || !err.needsOTP) throw err;
        const code = await confirm({ title: "Confirme com MFA", message: "Esta ação exige o código do seu app autenticador.", otp: true, confirmLabel: "Confirmar" });
        if (!code) throw new ApiError(0, "cancelado", 0);
        return fn(code);
      }
    },
    [confirm],
  );

  return (
    <Ctx.Provider value={{ confirm, withOTP }}>
      {children}
      {ask && (
        <Dialog
          ask={ask}
          onDone={(v) => {
            ask.resolve(v);
            setAsk(null);
          }}
        />
      )}
    </Ctx.Provider>
  );
}

export function useDialogs(): DialogsApi {
  const v = useContext(Ctx);
  if (!v) throw new Error("useDialogs fora do DialogsProvider");
  return v;
}

function Dialog({ ask, onDone }: { ask: Ask; onDone: (v: string | null) => void }) {
  const [value, setValue] = useState(ask.input ?? "");
  const input = useRef<HTMLInputElement>(null);
  const ok = useRef<HTMLButtonElement>(null);
  const needsInput = ask.otp || ask.typed !== undefined || ask.input !== undefined;
  const valid = ask.otp ? /^\d{6}$/.test(value) : ask.typed === undefined || value === ask.typed;

  useEffect(() => {
    (needsInput ? input.current : ok.current)?.focus();
  }, [needsInput]);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (valid) onDone(needsInput ? value : "ok");
  };

  return (
    <div className="menu-backdrop" onMouseDown={(e) => e.target === e.currentTarget && onDone(null)}>
      <form className="dialog" role="dialog" aria-modal="true" aria-label={ask.title} onSubmit={submit} onKeyDown={(e) => e.key === "Escape" && onDone(null)}>
        <h2>{ask.title}</h2>
        {ask.input === undefined && <p>{ask.message}</p>}
        {ask.input !== undefined && (
          <label>
            {ask.message}
            <input ref={input} value={value} onChange={(e) => setValue(e.target.value)} autoComplete="off" />
          </label>
        )}
        {ask.typed !== undefined && (
          <label>
            <span>
              Digite <code>{ask.typed}</code> para confirmar
            </span>
            <input ref={input} value={value} onChange={(e) => setValue(e.target.value)} autoComplete="off" />
          </label>
        )}
        {ask.otp && (
          <label>
            Código TOTP
            <input ref={input} value={value} onChange={(e) => setValue(e.target.value.replace(/\D/g, "").slice(0, 6))} inputMode="numeric" autoComplete="one-time-code" />
          </label>
        )}
        <div className="dialog-actions">
          <button type="button" className="btn" onClick={() => onDone(null)}>
            Cancelar
          </button>
          <button ref={ok} type="submit" className={ask.danger ? "btn danger" : "btn primary-btn"} disabled={!valid}>
            {ask.confirmLabel ?? "Confirmar"}
          </button>
        </div>
      </form>
    </div>
  );
}