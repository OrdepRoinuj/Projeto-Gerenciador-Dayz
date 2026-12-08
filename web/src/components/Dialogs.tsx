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

interface AskState extends Ask {
  resolve: (v: string | null) => void;
  /**
   * Validacao assincrona opcional executada antes de fechar o dialogo (ex.: validar TOTP na API).
   * Se devolver uma string, mantem o dialogo aberto exibindo o erro em destaque e limpa o campo OTP.
   */
  onSubmit?: (value: string) => Promise<string | null>;
}

interface DialogsApi {
  confirm: (a: Ask) => Promise<string | null>;
  /** Roda fn; se a API pedir MFA, pergunta o codigo TOTP e repete com ele. */
  withOTP: <T>(fn: (otp?: string) => Promise<T>) => Promise<T>;
}

const Ctx = createContext<DialogsApi | null>(null);

function isUnconfiguredTOTP(err: ApiError): boolean {
  const m = err.message.toLowerCase();
  return m.includes("configure") || m.includes("sem totp");
}

function isRejectedTOTP(err: unknown): err is ApiError {
  if (!(err instanceof ApiError)) return false;
  if (err.status !== 403 && err.status !== 401) return false;
  if (isUnconfiguredTOTP(err)) return false;
  const m = err.message.toLowerCase();
  return m.includes("totp") || m.includes("otp") || m.includes("mfa");
}

function rejectedTOTPMessage(err: ApiError): string {
  const m = err.message.toLowerCase();
  if (m.includes("ja usado") || m.includes("já usado")) {
    return "Código TOTP inválido ou já utilizado. Tente novamente.";
  }
  if (m.includes("expirad")) {
    return "Código TOTP expirado. Tente novamente.";
  }
  return "Código TOTP inválido. Tente novamente.";
}

export function DialogsProvider({ children }: { children: ReactNode }) {
  const [ask, setAsk] = useState<AskState | null>(null);

  const confirm = useCallback((a: Ask) => new Promise<string | null>((resolve) => setAsk({ ...a, resolve })), []);

  const withOTP = useCallback(async <T,>(fn: (otp?: string) => Promise<T>): Promise<T> => {
    try {
      return await fn();
    } catch (err) {
      if (!(err instanceof ApiError) || !err.needsOTP || isUnconfiguredTOTP(err)) throw err;

      let result!: T;
      let hasResult = false;
      let fatalErr: unknown = null;

      const accepted = await new Promise<string | null>((resolve) =>
        setAsk({
          title: "Confirme com MFA",
          message: "Esta ação exige o código do seu app autenticador.",
          otp: true,
          confirmLabel: "Confirmar",
          resolve,
          onSubmit: async (code) => {
            try {
              result = await fn(code);
              hasResult = true;
              return null;
            } catch (retryErr) {
              if (isRejectedTOTP(retryErr)) {
                return rejectedTOTPMessage(retryErr);
              }
              fatalErr = retryErr;
              return null;
            }
          },
        }),
      );

      if (fatalErr) throw fatalErr;
      if (!accepted || !hasResult) throw new ApiError(0, "cancelado", 0);
      return result;
    }
  }, []);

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

function Dialog({ ask, onDone }: { ask: AskState; onDone: (v: string | null) => void }) {
  const [value, setValue] = useState(ask.input ?? "");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const input = useRef<HTMLInputElement>(null);
  const ok = useRef<HTMLButtonElement>(null);
  const needsInput = ask.otp || ask.typed !== undefined || ask.input !== undefined;
  const valid = ask.otp ? /^\d{6}$/.test(value) : ask.typed === undefined || value === ask.typed;

  useEffect(() => {
    (needsInput ? input.current : ok.current)?.focus();
  }, [needsInput]);

  const cancel = () => {
    if (!submitting) onDone(null);
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!valid || submitting) return;
    const out = needsInput ? value : "ok";
    if (!ask.onSubmit) {
      onDone(out);
      return;
    }
    setSubmitting(true);
    setError(null);
    const errMsg = await ask.onSubmit(out);
    if (errMsg) {
      setSubmitting(false);
      setError(errMsg);
      if (ask.otp) setValue("");
      setTimeout(() => input.current?.focus(), 0);
      return;
    }
    onDone(out);
  };

  return (
    <div className="menu-backdrop" onMouseDown={(e) => e.target === e.currentTarget && cancel()}>
      <form className="dialog" role="dialog" aria-modal="true" aria-label={ask.title} onSubmit={(e) => void submit(e)} onKeyDown={(e) => e.key === "Escape" && cancel()}>
        <h2>{ask.title}</h2>
        {ask.input === undefined && <p>{ask.message}</p>}
        {ask.input !== undefined && (
          <label>
            {ask.message}
            <input ref={input} value={value} onChange={(e) => setValue(e.target.value)} autoComplete="off" disabled={submitting} />
          </label>
        )}
        {ask.typed !== undefined && (
          <label>
            <span>
              Digite <code>{ask.typed}</code> para confirmar
            </span>
            <input ref={input} value={value} onChange={(e) => setValue(e.target.value)} autoComplete="off" disabled={submitting} />
          </label>
        )}
        {ask.otp && (
          <label>
            Código TOTP
            <input
              ref={input}
              value={value}
              onChange={(e) => {
                const next = e.target.value.replace(/\D/g, "").slice(0, 6);
                setValue(next);
                if (error && next.length > 0) setError(null);
              }}
              inputMode="numeric"
              autoComplete="one-time-code"
              pattern="[0-9]*"
              maxLength={6}
              aria-invalid={error ? "true" : undefined}
              disabled={submitting}
            />
          </label>
        )}
        {error && (
          <p className="dialog-error" role="alert">
            {error}
          </p>
        )}
        <div className="dialog-actions">
          <button type="button" className="btn" onClick={cancel} disabled={submitting}>
            Cancelar
          </button>
          <button ref={ok} type="submit" className={ask.danger ? "btn danger" : "btn primary-btn"} disabled={!valid || submitting}>
            {submitting ? "Validando..." : (ask.confirmLabel ?? "Confirmar")}
          </button>
        </div>
      </form>
    </div>
  );
}
