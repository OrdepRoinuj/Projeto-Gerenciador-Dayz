import { describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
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
    const input = await screen.findByLabelText("Código TOTP");
    const ok = screen.getByRole("button", { name: "Confirmar" });
    await user.type(input, "12a34");
    expect((ok as HTMLButtonElement).disabled).toBe(true);
    await user.type(input, "56");
    await user.click(ok);
    await waitFor(() => expect(screen.getByRole("status").textContent).toBe("ok com 123456"));
    expect(fn).toHaveBeenCalledTimes(2);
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