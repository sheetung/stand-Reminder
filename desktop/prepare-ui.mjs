// Copy the one existing control-center frontend into Tauri's embedded assets.
// There is no development HTTP server and no second UI implementation.
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const desktop = path.dirname(fileURLToPath(import.meta.url));
const source = path.join(desktop, '..', 'internal', 'web');
const destination = path.join(desktop, 'dist');
const entries = fs.readdirSync(source, { withFileTypes: true })
  .filter(entry => entry.isDirectory() || /\.(?:html|css|js)$/.test(entry.name));
fs.mkdirSync(destination, { recursive: true });
for (const entry of entries) {
  fs.cpSync(path.join(source, entry.name), path.join(destination, entry.name), { recursive: true });
}
console.log(`Embedded control center: ${entries.length} assets`);
