import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { DialogsProvider } from "./components/Dialogs";
import { useLifecycle } from "./actions";

function Harness() {
  const act = useLifecycle({ id: "chernarus_1", name: "Chernarus #1" });
  return (
    <div>
      <button type="button" onClick={() => void act.run("start")}>
        Iniciar
      </button>
      {act.notice && <span role="status">{act.notice}</span>}
      {act.error && <span role="alert">{act.error}</span>}
    </div>
  );
}

function renderHarness() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <DialogsProvider>
        <Harness />
      </DialogsProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe("useLifecycle (C2 202 Accepted + 409 Conflict)", () => {
  it("exibe feedback com job_id ao receber 202 Accepted", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
      new Response(JSON.stringify({ instance_id: "chernarus_1", job_id: "01JABC1234567890" }), {
        status: 202,
        headers: { "Content-Type": "application/json" },
      }),
    );

    const user = userEvent.setup();
    renderHarness();
    await user.click(screen.getByRole("button", { name: "Iniciar" }));

    const status = await screen.findByRole("status");
    expect(status.textContent).toContain("Início em andamento");
    expect(status.textContent).toContain("01JABC1234");
  });

  it("exibe erro claro de operacao em andamento ao receber 409 Conflict", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          error: "operation_in_progress: ja existe uma operacao em andamento na instancia chernarus_1",
          exit_code: 4,
        }),
        {
          status: 409,
          headers: { "Content-Type": "application/json" },
        },
      ),
    );

    const user = userEvent.setup();
    renderHarness();
    await user.click(screen.getByRole("button", { name: "Iniciar" }));

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Operação já em andamento");
    expect(alert.textContent).toContain("operation_in_progress");
  });
});
