import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { ApiError } from "../api";
import { DialogsProvider, useDialogs } from "./Dialogs";

function Probe({ fn }: { fn: (otp?: string) => Promise<string> }) {
  const { withOTP, confirm } = useDialogs();
  const [out, setOut] = useState("");
  return (
    <>
      <button onClick={() => withOTP(fn).then(setOut, (e: Error) => setOut("erro: " + e.message))}>rodar</button>
      <button onClick={() => confirm({ title: "Excluir x?", message: "", typed: "chernarus_1" }).then((v) => setOut(String(v)))}>excluir</button>
      <output>{out}</output>
    </>
  );
}

afterEach(() => cleanup());

describe("Dialogs", () => {
  it("withOTP pede o codigo quando a API exige MFA e repete com ele", async () => {
    const fn = vi.fn(async (otp?: string) => {
      if (!otp) throw new ApiError(403, "auth: esta acao exige o codigo TOTP (cabecalho X-Ord-OTP)", 5);
      return "ok com " + otp;
    });
    render(
      <DialogsProvider>
        <Probe fn={fn} />
      </DialogsProvider>,
    );
    const user = userEvent.setup();
    await user.click(screen.getByText("rodar"));
    const input = (await screen.findByLabelText("Código TOTP")) as HTMLInputElement;
    expect(input.getAttribute("inputmode")).toBe("numeric");
    expect(input.getAttribute("autocomplete")).toBe("one-time-code");
    expect(input.getAttribute("pattern")).toBe("[0-9]*");
    expect(input.maxLength).toBe(6);
    const ok = screen.getByRole("button", { name: "Confirmar" });
    await user.type(input, "12a34");
    expect((ok as HTMLButtonElement).disabled).toBe(true);
    await user.type(input, "56");
    await user.click(ok);
    await waitFor(() => expect(screen.getByRole("status").textContent).toBe("ok com 123456"));
    expect(fn).toHaveBeenCalledTimes(2);
  });

  it("withOTP exibe estado Validando..., mantem dialogo aberto com erro inline e limpa campo ao rejeitar TOTP", async () => {
    let rejectFirstTry!: (err: unknown) => void;
    const fn = vi.fn((otp?: string) => {
      if (!otp) return Promise.reject(new ApiError(403, "auth: esta acao exige o codigo TOTP (cabecalho X-Ord-OTP)", 5));
      if (otp === "000000") {
        return new Promise<string>((_, reject) => {
          rejectFirstTry = reject;
        });
      }
      return Promise.resolve("ok com " + otp);
    });

    render(
      <DialogsProvider>
        <Probe fn={fn} />
      </DialogsProvider>,
    );
    const user = userEvent.setup();
    await user.click(screen.getByText("rodar"));
    const input = (await screen.findByLabelText("Código TOTP")) as HTMLInputElement;
    await user.type(input, "000000");
    await user.click(screen.getByRole("button", { name: "Confirmar" }));

    // Enquanto valida: botao desabilitado e texto "Validando..."
    const validatingBtn = (await screen.findByRole("button", { name: "Validando..." })) as HTMLButtonElement;
    expect(validatingBtn.disabled).toBe(true);
    expect((screen.getByRole("button", { name: "Cancelar" }) as HTMLButtonElement).disabled).toBe(true);

    // API rejeita TOTP: mantem aberto, limpa campo e exibe erro em destaque
    rejectFirstTry(new ApiError(403, "auth: codigo TOTP invalido ou ja usado", 5));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Código TOTP inválido");
    expect(screen.getByRole("dialog", { name: "Confirme com MFA" })).toBeTruthy();
    expect(input.value).toBe("");

    // Nova tentativa com codigo valido fecha o dialogo e resolve
    await user.type(input, "654321");
    await user.click(screen.getByRole("button", { name: "Confirmar" }));
    await waitFor(() => expect(screen.getByRole("status").textContent).toBe("ok com 654321"));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(fn).toHaveBeenCalledTimes(3);
  });

  it("confirmacao com slug so libera quando o texto confere; Esc cancela", async () => {
    render(
      <DialogsProvider>
        <Probe fn={async () => ""} />
      </DialogsProvider>,
    );
    const user = userEvent.setup();
    await user.click(screen.getByText("excluir"));
    const input = await screen.findByLabelText(/Digite/);
    await user.type(input, "chernarus");
    expect((screen.getByRole("button", { name: "Confirmar" }) as HTMLButtonElement).disabled).toBe(true);
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.getByRole("status").textContent).toBe("null"));
  });
});
