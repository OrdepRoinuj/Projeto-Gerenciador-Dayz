# Fontes do protótipo do ToxicLoopZ

Esta pasta guarda o que é preciso para refazer o protótipo visual. As páginas e imagens prontas ficam na pasta acima (`prototipo/`).

## Conteúdo

| Caminho | O que é |
| :--- | :--- |
| `telas/Main.dc.html` | Infra & Operações: Visão geral (tela inicial) com o menu hambúrguer. Prop `menuOpen` deixa o menu aberto. |
| `telas/Instancia.dc.html` | Infra & Operações: instância, console e RCon. |
| `telas/Conteudo.dc.html` | Editor de Conteúdo: Loot (`types.xml`). |
| `telas/canvas.json` | Índice do canvas publicado (posição e título de cada tela). |
| `scripts/dc2html.js` | Converte um `.dc.html` (template + `renderVals`) em HTML estático. |
| `scripts/use-logo.js` | Troca o emblema provisório por `logo-die.jpg` nos HTML estáticos. |
| `scripts/build-proto.js` | Gera as quatro páginas estáticas de uma vez e liga o menu entre elas. |
| `scripts/capturar-jpg.ps1` | Captura as páginas em JPG com o Chrome headless. |
| `scripts/prep-canvas.js` | Prepara cópias das telas para o canvas, com o logo enviado como asset. |

As telas usam o formato `.dc.html` do canvas de design do Claude: HTML com `{{campos}}`, `<sc-for>`/`<sc-if>` e uma classe `Component` que fornece os dados.

## Regenerar o protótipo estático

Requer Node.js e Google Chrome. Na pasta `prototipo/fonte/scripts`:

```powershell
node build-proto.js ..\telas ..\..
```

```powershell
.\capturar-jpg.ps1
```

O primeiro comando gera `index.html`, `index-menu.html`, `instancia.html` e `conteudo.html` em `prototipo/`. O segundo atualiza os quatro `ToxicLoopZ-*.jpg`.

Para trocar o logo, substitua `prototipo/logo-die.jpg` (quadrado, idealmente 700×700) e rode só a captura.

## Atualizar o canvas publicado

Canvas: https://claude.ai/artifact/WrwGjYMEwr7FfMLbkPMi4j (privado até ser compartilhado).

1. Envie `logo-die.jpg` como asset do canvas e anote o endereço `/_blob/<id>`. O logo atual é `/_blob/cbb83db0ce270624729356cb9897e744`.
2. Prepare as cópias: `node prep-canvas.js ..\telas <pasta>\project /_blob/<id>`
3. Publique `project/canvas.json` e os três `.dc.html` dessa pasta no canvas.
