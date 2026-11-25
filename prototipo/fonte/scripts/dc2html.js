// Converte um .dc.html (template + renderVals) em HTML estático autônomo.
// Uso: node dc2html.js <entrada.dc.html> <saida.html> <mapaLinksJSON>
const fs = require('fs');
const [, , input, output, linkMapJson, propsJson] = process.argv;
const linkMap = JSON.parse(linkMapJson || '{}');
const props = JSON.parse(propsJson || '{}');
const src = fs.readFileSync(input, 'utf8');

// Lógica: avalia a classe Component com um DCLogic mínimo.
const script = src.match(/<script type="text\/x-dc"[^>]*>([\s\S]*?)<\/script>/)[1];
class DCLogic { constructor() { this.props = {}; this.state = {}; } setState() {} }
const Component = new Function('DCLogic', script + '\nreturn Component;')(DCLogic);
const comp = new Component();
comp.props = props;
const vals = comp.renderVals();

const title = (src.match(/<title>([\s\S]*?)<\/title>/) || [, 'ToxicLoopZ'])[1];
const lang = (src.match(/<html lang="([^"]+)"/) || [, 'pt-BR'])[1];
const helmet = src.match(/<helmet>([\s\S]*?)<\/helmet>/)[1];
let body = src.match(/<x-dc>[\s\S]*?<\/helmet>([\s\S]*?)<\/x-dc>/)[1];

const lookup = (path, scope) => path.trim().split('.').reduce((o, k) => (o == null ? undefined : o[k]), scope);
const esc = (v) => String(v).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');

function render(tpl, scope) {
  tpl = tpl.replace(/<sc-for list="\{\{\s*([\w.$]+)\s*\}\}" as="(\w+)"[^>]*>([\s\S]*?)<\/sc-for>/g, (_, list, as, inner) =>
    (lookup(list, scope) || []).map((item, i) => render(inner, { ...scope, [as]: item, $index: i })).join(''));
  tpl = tpl.replace(/<sc-if value="\{\{\s*([\w.$]+)\s*\}\}"[^>]*>([\s\S]*?)<\/sc-if>/g, (_, cond, inner) =>
    (lookup(cond, scope) ? render(inner, scope) : ''));
  return tpl.replace(/\{\{\s*([\w.$]+)\s*\}\}/g, (_, p) => {
    const v = lookup(p, scope);
    if (v === undefined) throw new Error('Hole sem valor: ' + p);
    return esc(v);
  });
}

let html = render(body, vals).replace(/<!--[\s\S]*?-->\n?/g, '');
for (const [from, to] of Object.entries(linkMap)) html = html.split(`href="${from}"`).join(`href="${to}"`);
const head = render(helmet, vals);

const out = `<!doctype html>
<html lang="${lang}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>${title}</title>
${head.trim()}
</head>
<body>
${html.trim()}
</body>
</html>
`;
fs.writeFileSync(output, out, 'utf8');
console.log('ok', output, out.length, 'bytes');
