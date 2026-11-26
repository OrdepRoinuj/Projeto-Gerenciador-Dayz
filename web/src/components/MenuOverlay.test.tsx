import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { MenuOverlay } from "./MenuOverlay";
import { areas } from "../nav";

function setup(onClose = vi.fn()) {
  render(
    <MemoryRouter initialEntries={["/ops/queue"]}>
      <MenuOverlay id="m" areas={areas} currentArea="ops" onClose={onClose} />
    </MemoryRouter>,
  );
  return onClose;
}

describe("MenuOverlay (spec §12.2)", () => {
  it("abre com foco na tela atual e marca a area atual", () => {
    setup();
    expect(screen.getByRole("dialog", { name: "Menu" })).toBeTruthy();
    expect(document.activeElement?.textContent).toBe("Fila SteamCMD");
    expect(screen.getByText("atual")).toBeTruthy();
  });

  it("setas andam entre os itens e Esc fecha", async () => {
    const onClose = setup();
    const user = userEvent.setup();
    await user.keyboard("{ArrowDown}");
    expect(document.activeElement?.textContent).toBe("Backups e Wipes");
    await user.keyboard("{ArrowUp}{ArrowUp}");
    expect(document.activeElement?.textContent).toBe("Mods e Depósito");
    await user.keyboard("{Escape}");
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("Tab fica preso no painel", async () => {
    setup();
    const user = userEvent.setup();
    screen.getByRole("link", { name: "Rascunho e publicação" }).focus();
    await user.tab();
    expect(document.activeElement?.getAttribute("aria-label")).toBe("Fechar menu");
  });

  it("clicar fora ou escolher uma tela fecha", async () => {
    const onClose = setup();
    const user = userEvent.setup();
    await user.click(screen.getByRole("link", { name: "Instâncias" }));
    expect(onClose).toHaveBeenCalledTimes(1);
    await user.click(document.querySelector(".menu-backdrop")!);
    expect(onClose).toHaveBeenCalledTimes(2);
  });
});