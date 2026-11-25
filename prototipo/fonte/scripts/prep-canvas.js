// Prepara cópias das telas para publicar no canvas, trocando o emblema SVG
// provisório pelo logo enviado como asset do canvas (/_blob/<id>).
// Uso: node prep-canvas.js <pasta-telas> <pasta-saida> </_blob/id>
const fs = require('fs');
const path = require('path');
const [, , src, dst, blob] = process.argv;
if (!src || !dst || !blob) {
  console.error('Uso: node prep-canvas.js <pasta-telas> <pasta-saida> </_blob/id>');
  process.exit(2);
}
const alt = 'Logo DIE ToxicLoopZ, Divisão ADM: ouroboros envolvendo o símbolo de risco biológico';
const brandRe = /<div style="display: flex; align-items: center; gap: 12px">\s*<svg width="52"[\s\S]*?<\/svg>\s*<div style="display: flex; flex-direction: column; gap: 2px">/;
const brandRep = `<div style="display: flex; flex-direction: column; align-items: center; gap: 12px; text-align: center">
      <img src="${blob}" alt="${alt}" width="196" height="196" style="width: 196px; height: 196px; object-fit: cover; mix-blend-mode: lighten; display: block">
      <div style="display: flex; flex-direction: column; gap: 4px; align-items: center">`;
const smallRe = /<svg width="36" height="36" viewBox="0 0 64 64" aria-hidden="true">[\s\S]*?<\/svg>/;
const smallRep = `<img src="${blob}" alt="" width="52" height="52" style="width: 52px; height: 52px; object-fit: cover; mix-blend-mode: lighten; display: block">`;

fs.mkdirSync(dst, { recursive: true });
for (const f of ['Main.dc.html', 'Conteudo.dc.html', 'Instancia.dc.html']) {
  let h = fs.readFileSync(path.join(src, f), 'utf8');
  if (brandRe.test(h)) h = h.replace(brandRe, brandRep);
  else if (smallRe.test(h)) h = h.replace(smallRe, smallRep);
  else throw new Error('Nenhum emblema encontrado em ' + f);
  fs.writeFileSync(path.join(dst, f), h, 'utf8');
  console.log('ok', f);
}
fs.copyFileSync(path.join(src, 'canvas.json'), path.join(dst, 'canvas.json'));
console.log('canvas.json copiado');
