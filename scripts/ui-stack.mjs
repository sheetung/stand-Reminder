// Loads the control center in headless Edge with an early error hook that
// records the real stack into the DOM, so the failure can be read back.
import http from 'node:http';
import fs from 'node:fs';
import path from 'node:path';
import { spawn } from 'node:child_process';

const dir = path.resolve(process.argv[2] || 'internal/web');
const edge = 'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe';
const types = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript', '.css': 'text/css', '.json': 'application/json', '.woff2': 'font/woff2', '.woff': 'font/woff' };

const status = {
  version: 'v0.8.0', has_update: false, status: 'active', idle_seconds: 4,
  idle_accumulated_seconds: 0, accumulated_seconds: 1520, remaining_seconds: 1180,
  remind_after_minutes: 45, idle_reset_minutes: 5, check_interval_seconds: 5,
  detection_mode: 'smart', idle_threshold_seconds: 60, media_compensation: true,
  media_compensation_cap_minutes: 120, app_tracking_enabled: true,
  audio_detection_enabled: false, excluded_apps: 'spotify.exe', data_retention_days: 90,
  record_window_titles: false, notification_title: 'Stand Reminder',
  notification_message: 'Time to stretch.', notification_error: '', locale: 'zh-CN', theme: 'system',
  paused: false, on_break: false, break_ends_at: '', updated_at: '2026-12-03T09:12:00Z',
};
const hhmm = min => `${String(Math.floor(min / 60)).padStart(2, '0')}:${String(min % 60).padStart(2, '0')}`;
const usage = [
  { app_key: 'code.exe', name: 'Visual Studio Code', foreground_seconds: 9120, interactive_seconds: 8400, passive_seconds: 720, sessions: 14 },
  { app_key: 'msedge.exe', name: 'Microsoft Edge', foreground_seconds: 4680, interactive_seconds: 2400, passive_seconds: 2280, sessions: 9 },
];
const names = Object.fromEntries(usage.map(a => [a.app_key, a.name]));
const timeline = [
  [0, 95, 'code.exe', 'foreground_interactive'],
  [95, 130, 'msedge.exe', 'foreground_passive'],
  [130, 240, 'code.exe', 'foreground_interactive'],
].map(([f, t, k, type]) => ({ app_key: k, name: names[k], start: hhmm(f + 510), end: hhmm(t + 510), type }));
const stats = {
  range: 'today', total_work_seconds: 3120, total_idle_seconds: 1440,
  total_break_seconds: 600, total_paused_seconds: 240, total_reminders: 2,
  bars: Array.from({ length: 288 }, (_, slot) => {
    const minutes = slot * 5;
    const bar = { key: String(slot).padStart(3, '0'), label: minutes % 60 === 0 ? `${String(minutes / 60).padStart(2, '0')}:00` : '',
      work_seconds: 0, idle_seconds: 300, break_seconds: 0, paused_seconds: 0 };
    if (minutes >= 540 && minutes < 690) { bar.work_seconds = 300; bar.idle_seconds = 0; }
    bar.total_seconds = bar.work_seconds + bar.break_seconds + bar.idle_seconds + bar.paused_seconds;
    bar.dominant = ['work', 'break', 'paused', 'idle'].find(id => bar[`${id}_seconds`] > 0) || '';
    return bar;
  }),
};

const CATCH = `<script>
window.__errs = [];
window.addEventListener('error', e => {
  window.__errs.push((e.error && e.error.stack) || e.message);
});
window.addEventListener('unhandledrejection', e => {
  window.__errs.push('REJECT ' + ((e.reason && e.reason.stack) || e.reason));
});
</script>`;

const server = http.createServer((req, res) => {
  const url = new URL(req.url, 'http://x');
  const send = (v, type = 'application/json') => {
    res.writeHead(200, { 'Content-Type': type });
    res.end(type === 'application/json' ? JSON.stringify(v) : v);
  };
  if (url.pathname === '/api/status') return send(status);
  if (url.pathname === '/api/stats') return send(stats);
  if (url.pathname === '/api/app-usage') return send(usage);
  if (url.pathname === '/api/app-timeline') return send(timeline);
  if (url.pathname.startsWith('/api/')) return send({ ok: true, locale: 'zh-CN' });
  const file = url.pathname === '/' ? '/index.html' : url.pathname;
  const full = path.join(dir, file);
  if (!full.startsWith(dir) || !fs.existsSync(full)) { res.writeHead(404); return res.end('nope'); }
  if (file === '/index.html') {
    let html = fs.readFileSync(full, 'utf8');
    html = html.replace('<head>', '<head>' + CATCH);
    // Print captured errors into the DOM where the reader can find them.
    html = html.replace('</body>', `<script>
      setTimeout(() => {
        const box = document.createElement('pre');
        box.id = '__errbox';
        box.textContent = 'ERRORS:' + JSON.stringify(window.__errs, null, 1);
        document.body.append(box);
      }, 2500);
    </script></body>`);
    return send(html, types['.html']);
  }
  send(fs.readFileSync(full, 'utf8'), types[path.extname(full)] || 'application/octet-stream');
});

const run = route => new Promise((resolve, reject) => {
  const profile = fs.mkdtempSync(path.join(process.env.TEMP || '/tmp', 'sr-stack-'));
  const child = spawn(edge, ['--headless=new', '--disable-gpu', `--user-data-dir=${profile}`,
    '--virtual-time-budget=8000', '--dump-dom', `http://127.0.0.1:${server.address().port}/${route}`]);
  let out = '';
  child.stdout.on('data', d => { out += d; });
  child.on('error', reject);
  child.on('close', () => { fs.rmSync(profile, { recursive: true, force: true }); resolve(out); });
});

await new Promise(r => server.listen(0, '127.0.0.1', r));
for (const route of ['', '#apps', '#settings']) {
  const dom = await run(route);
  const box = dom.match(/id="__errbox">([\s\S]*?)<\/pre>/);
  console.log(`--- ${route || 'overview'} ---`);
  console.log(box ? box[1].replace(/&quot;/g, '"').replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&amp;/g, '&') : 'no error box');
}
server.close();
