import { describe, expect, it } from "vitest";
import { banCmd, kickCmd, oneLine, sayCmd } from "./rconCmd";

describe("comandos RCon", () => {
  it("quebra de linha no motivo nao vira segundo comando", () => {
    expect(kickCmd(3, "flood\n#shutdown")).toBe("kick 3 flood #shutdown");
    expect(oneLine("a\r\n\tb\u0000c")).toBe("a b c");
  });
  it("motivo vazio usa o padrao; ban com minutos invalidos vira 0 (permanente)", () => {
    expect(kickCmd(1, "  ")).toBe("kick 1 Expulso pela administração");
    expect(banCmd(2, 60, "cheat")).toBe("ban 2 60 cheat");
    expect(banCmd(2, -5, "")).toBe("ban 2 0 Banido pela administração");
  });
  it("mensagem vazia nao envia nada", () => {
    expect(sayCmd("  \n ")).toBeNull();
    expect(sayCmd("Reinício em 5 min")).toBe("say -1 Reinício em 5 min");
  });
});