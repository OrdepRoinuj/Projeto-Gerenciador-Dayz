// Gera o protótipo estático do ToxicLoopZ a partir dos .dc.html.
// Uso: node build-proto.js <pasta-dos-dc> <pasta-de-saida>
const { execFileSync } = require('child_process');
const fs = require('fs');
const path = require('path');
const [, , src, out] = process.argv;
const here = __dirname;
const map = JSON.stringify({ 'Main.dc.html': 'index.html', 'Instancia.dc.html': 'instancia.html', 'Conteudo.dc.html': 'conteudo.html' });

const pages = [
  ['Main.dc.html', 'index.html', {}],
  ['Main.dc.html', 'index-menu.html', { menuOpen: true }],
  ['Instancia.dc.html', 'instancia.html', {}],
  ['Conteudo.dc.html', 'conteudo.html', {}],
];
for (const [dc, html, props] of pages) {
  execFileSync('node', [path.join(here, 'dc2html.js'), path.join(src, dc), path.join(out, html), map, JSON.stringify(props)], { stdio: 'inherit' });
}
execFileSync('node', [path.join(here, 'use-logo.js'), ...pages.map(p => path.join(out, p[1]))], { stdio: 'inherit' });

// Navegação do menu nas páginas estáticas (sem o runtime do canvas).
const inject = (file, js) => {
  const f = path.join(out, file);
  const h = fs.readFileSync(f, 'utf8').replace('</body>', `<script data-proto-nav>\n${js}\n</script>\n</body>`);
  fs.writeFileSync(f, h, 'utf8');
};
inject('index.html', `document.querySelector('[aria-controls="menu-areas"]').addEventListener('click', () => { location.href = 'index-menu.html'; });`);
inject('index-menu.html', [
  `document.querySelectorAll('[aria-label="Fechar menu"]').forEach(b => b.addEventListener('click', () => { location.href = 'index.html'; }));`,
  `document.querySelector('[aria-controls="menu-areas"]').addEventListener('click', () => { location.href = 'index.html'; });`,
  `document.addEventListener('keydown', e => { if (e.key === 'Escape') location.href = 'index.html'; });`,
  `document.querySelector('#menu-areas [aria-label="Fechar menu"]').focus();`,
].join('\n'));
inject('conteudo.html', `document.querySelector('[aria-label="Abrir menu de áreas"]').setAttribute('href', 'index-menu.html');`);
console.log('protótipo gerado em', out);
