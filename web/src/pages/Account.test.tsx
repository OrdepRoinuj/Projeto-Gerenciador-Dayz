import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { DialogsProvider } from "../components/Dialogs";
import { Account } from "./Account";

const reloadMeMock = vi.fn(async () => {});
const logoutMock = vi.fn(async () => {});
let mockMe = {
  kind: "user" as const,
  id: "u1",
  name: "operador",
  has_totp: false,
  global_role: "admin" as const,
  max_role: "admin" as const,
  instance_roles: {},
};

vi.mock("../auth", () => ({
  useAuth: () => ({
    me: mockMe,
    logout: logoutMock,
    reloadMe: reloadMeMock,
  }),
}));

const apiMock = vi.fn();

vi.mock("../api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api")>();
  return {
    ...actual,
    api: (...args: unknown[]) => apiMock(...args),
  };
});

function renderAccount() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <DialogsProvider>
        <Account />
      </DialogsProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  apiMock.mockReset();
  reloadMeMock.mockClear();
  logoutMock.mockClear();
  mockMe = { ...mockMe, has_totp: false };
});

describe("Account — enrolamento TOTP em duas etapas (C7)", () => {
  it("exige senha atual na etapa 1 e so ativa apos confirmar codigo na etapa 2", async () => {
    apiMock.mockImplementation(async (path: string) => {
      if (path === "/api/auth/totp") {
        return {
          secret: "JBSWY3DPEHPK3PXP",
          otpauth_url: "otpauth://totp/ToxicLoopZ:operador?secret=JBSWY3DPEHPK3PXP",
        };
      }
      if (path === "/api/auth/totp/confirm") {
        return undefined;
      }
      throw new Error(`unexpected path: ${path}`);
    });

    renderAccount();
    const user = userEvent.setup();

    await user.type(screen.getByLabelText("Senha atual para TOTP"), "minha-senha-atual-123");
    await user.click(screen.getByRole("button", { name: "Configurar TOTP" }));

    // Etapa 1 exibe o segredo pendente sem chamar reloadMe ainda.
    await screen.findByText("JBSWY3DPEHPK3PXP");
    expect(apiMock).toHaveBeenCalledWith("/api/auth/totp", {
      method: "POST",
      body: { current_password: "minha-senha-atual-123" },
      otp: undefined,
    });
    expect(reloadMeMock).not.toHaveBeenCalled();

    // Etapa 2 exige codigo de 6 digitos e chama /api/auth/totp/confirm.
    const confirmBtn = screen.getByRole("button", { name: "Confirmar e ativar TOTP" }) as HTMLButtonElement;
    expect(confirmBtn.disabled).toBe(true);
    await user.type(screen.getByLabelText("Código TOTP de confirmação"), "123456");
    expect(confirmBtn.disabled).toBe(false);
    await user.click(confirmBtn);

    await screen.findByText("TOTP ativado com sucesso.");
    expect(apiMock).toHaveBeenCalledWith("/api/auth/totp/confirm", {
      method: "POST",
      body: { code: "123456" },
    });
    await waitFor(() => expect(reloadMeMock).toHaveBeenCalledTimes(1));
  });
});
