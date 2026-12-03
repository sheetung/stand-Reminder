import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';

const dir = process.argv[2] || 'internal/web';
const html = fs.readFileSync(path.join(dir, 'index.html'), 'utf8');
const jsFiles = ['stats-view.js', 'wave-chart.js', 'charts.js', 'desktop.js', '2048.js'];
const order = ['stats-view.js', 'wave-chart.js', 'charts.js', 'desktop.js', '2048.js'];
const locales = Object.fromEntries(['zh', 'en'].map(l => [l, JSON.parse(fs.readFileSync(path.join(dir, 'locales', l + '.json'), 'utf8'))]));

const ids = new Set([...html.matchAll(/\bid="([^"]+)"/g)].map(m => m[1]));
const htmlKeys = new Set([...html.matchAll(/data-i18n="([^"]+)"/g)].map(m => m[1]));
const labelKeys = new Set([...html.matchAll(/data-label="([^"]+)"/g)].map(m => m[1]));

let failed = false;
const fail = msg => { failed = true; console.log('FAIL', msg); };

for (const file of jsFiles) {
  const src = fs.readFileSync(path.join(dir, file), 'utf8');
  try { new vm.Script(src, { filename: file }); } catch (e) { fail(`${file} syntax: ${e.message}`); }
  for (const m of src.matchAll(/getElementById\(['"]([^'"]+)['"]\)/g)) {
    if (!ids.has(m[1])) fail(`${file} references missing id #${m[1]}`);
  }
  for (const m of src.matchAll(/querySelector(?:All)?\(['"]([^'"]+)['"]\)/g)) {
    const sel = m[1];
    if (/^#[\w-]+$/.test(sel) && !ids.has(sel.slice(1))) fail(`${file} references missing id ${sel}`);
  }
  for (const m of src.matchAll(/\bt\(['"]([\w.]+)['"]\)/g)) htmlKeys.add(m[1]);
}
for (const key of [...htmlKeys, ...labelKeys]) {
  for (const lang of ['zh', 'en']) {
    const parts = key.split('.');
    let v = locales[lang];
    for (const p of parts) v = v?.[p];
    if (typeof v !== 'string') fail(`locale ${lang} missing key ${key}`);
  }
}
for (const lang of ['zh', 'en']) {
  for (const key of labelKeys) if (!(key in locales[lang])) fail(`locale ${lang} missing data-label key ${key}`);
}
for (const file of ['desktop.css', 'stats-view.css', 'charts.css', '2048.css']) {
  const css = fs.readFileSync(path.join(dir, file), 'utf8');
  let depth = 0;
  for (const ch of css.replace(/\/\*[\s\S]*?\*\//g, '')) { if (ch === '{') depth++; else if (ch === '}') depth--; if (depth < 0) break; }
  if (depth !== 0) fail(`${file} unbalanced braces (${depth})`);
}
// Classic scripts share one global scope; compile them concatenated in load
// order so cross-file const/let collisions surface here rather than at runtime.
try {
  new vm.Script(order.map(f => fs.readFileSync(path.join(dir, f), 'utf8')).join('\n;\n'), { filename: 'bundle(all scripts)' });
} catch (e) {
  fail(`cross-script scope: ${e.message}`);
}
console.log(failed ? 'UI CHECK FAILED' : `UI CHECK OK — ${ids.size} ids, ${htmlKeys.size} keys, ${jsFiles.length} scripts`);
process.exit(failed ? 1 : 0);
