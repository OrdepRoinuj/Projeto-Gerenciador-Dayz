// Montagem dos comandos BattlEye enviados pela tela RCon. Texto livre (motivo, mensagem) vira uma
// linha so e sem caracteres de controle: uma quebra de linha nao pode virar um segundo comando.

export function oneLine(s: string): string {
  // eslint-disable-next-line no-control-regex
  return s.replace(/[\u0000-\u001f\u007f]+/g, " ").replace(/\s+/g, " ").trim();
}

export function kickCmd(player: number, reason: string): string {
  return `kick ${Math.trunc(player)} ${oneLine(reason) || "Expulso pela administração"}`;
}

/** minutes = 0 e ban permanente. */
export function banCmd(player: number, minutes: number, reason: string): string {
  const m = Number.isFinite(minutes) && minutes >= 0 ? Math.trunc(minutes) : 0;
  return `ban ${Math.trunc(player)} ${m} ${oneLine(reason) || "Banido pela administração"}`;
}

export function sayCmd(message: string): string | null {
  const m = oneLine(message);
  return m ? `say -1 ${m}` : null;
}