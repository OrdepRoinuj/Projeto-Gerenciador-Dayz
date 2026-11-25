// Troca o emblema SVG provisório pelo logo real (logo-die.jpg) nos HTML do protótipo.
// Uso: node use-logo.js <arquivo.html> [<arquivo.html> ...]
const fs = require('fs');
const alt = 'Logo DIE: ouroboros envolvendo o símbolo de risco biológico';

// Marca grande do menu lateral (visão geral, editor de conteúdo).
const brandRe = /<div style="display: flex; align-items: center; gap: 12px">\s*<svg width="52"[\s\S]*?<\/svg>\s*<div style="display: flex; flex-direction: column; gap: 2px">/;
const brandRep = `<div style="display: flex; flex-direction: column; align-items: center; gap: 12px; text-align: center">
      <img src="logo-die.jpg" alt="${alt}" width="196" height="196" style="width: 196px; height: 196px; object-fit: cover; mix-blend-mode: lighten; display: block">
      <div style="display: flex; flex-direction: column; gap: 4px; align-items: center">`;

// Emblema pequeno da barra superior (tela da instância).
const smallRe = /<svg width="36" height="36" viewBox="0 0 64 64" aria-hidden="true">[\s\S]*?<\/svg>/;
const smallRep = `<img src="logo-die.jpg" alt="" width="52" height="52" style="width: 52px; height: 52px; object-fit: cover; mix-blend-mode: lighten; display: block">`;

for (const file of process.argv.slice(2)) {
  let html = fs.readFileSync(file, 'utf8');
  if (brandRe.test(html)) html = html.replace(brandRe, brandRep);
  else if (smallRe.test(html)) html = html.replace(smallRe, smallRep);
  else throw new Error('Nenhum emblema encontrado em ' + file);
  fs.writeFileSync(file, html, 'utf8');
  console.log('logo ok', file);
}
