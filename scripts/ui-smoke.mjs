// Headless smoke test for the control center: serves internal/web with stub
// APIs, then loads each route in headless Edge and checks the rendered DOM.
// No screenshots — dump-dom only. Dev helper, not shipped.
import http from 'node:http';
import fs from 'node:fs';
import path from 'node:path';
import { spawn } from 'node:child_process';
import { fileURLToPath } from 'node:url';

const dir = path.resolve(process.argv[2] || 'internal/web');
const edge = 'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe';
const types = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript', '.css': 'text/css', '.json': 'application/json' };

const status = {
  version: 'v0.6.0', has_update: false, status: 'active', idle_seconds: 4,
  idle_accumulated_seconds: 0, accumulated_seconds: 1520, remaining_seconds: 1180,
  remind_after_minutes: 45, idle_reset_minutes: 5, check_interval_seconds: 5,
  detection_mode: 'smart', idle_threshold_seconds: 60, media_compensation: true,
  media_compensation_cap_minutes: 120, app_tracking_enabled: true,
  audio_detection_enabled: false, excluded_apps: 'spotify.exe', data_retention_days: 90,
  record_window_titles: false, notification_title: 'Stand Reminder',
  notification_message: 'Time to stretch.', notification_error: '', locale: 'zh-CN',
  paused: false, on_break: false, break_ends_at: '', updated_at: '2026-12-03T09:12:00Z',
};
const hhmm = min => `${String(Math.floor(min / 60)).padStart(2, '0')}:${String(min % 60).padStart(2, '0')}`;
const usage = [
  { app_key: 'code.exe', name: 'Visual Studio Code', foreground_seconds: 9120, interactive_seconds: 8400, passive_seconds: 720, sessions: 14 },
  { app_key: 'msedge.exe', name: 'Microsoft Edge', foreground_seconds: 4680, interactive_seconds: 2400, passive_seconds: 2280, sessions: 9 },
  { app_key: 'explorer.exe', name: '资源管理器', foreground_seconds: 1800, interactive_seconds: 1800, passive_seconds: 0, sessions: 21 },
  { app_key: 'spotify.exe', name: 'Spotify', foreground_seconds: 900, interactive_seconds: 240, passive_seconds: 660, sessions: 3 },
];
const names = Object.fromEntries(usage.map(app => [app.app_key, app.name]));
const timeline = [
  [0, 95, 'code.exe', 'foreground_interactive'],
  [95, 130, 'msedge.exe', 'foreground_passive'],
  [130, 240, 'code.exe', 'foreground_interactive'],
  [240, 300, 'spotify.exe', 'foreground_passive'],
].map(([from, to, key, type]) => ({ app_key: key, name: names[key], start: hhmm(from + 510), end: hhmm(to + 510), type }));

const stats = {
  range: 'today', total_work_seconds: 3120, total_idle_seconds: 1440,
  total_break_seconds: 600, total_paused_seconds: 240, total_reminders: 2,
  bars: Array.from({ length: 288 }, (_, slot) => {
    const minutes = slot * 5;
    const bar = {
      key: String(slot).padStart(3, '0'),
      label: minutes % 60 === 0 ? `${String(minutes / 60).padStart(2, '0')}:00` : '',
      work_seconds: 0, idle_seconds: 300, break_seconds: 0, paused_seconds: 0,
    };
    if ((minutes >= 540 && minutes < 690) || (minutes >= 900 && minutes < 960)) { bar.work_seconds = 300; bar.idle_seconds = 0; }
    if (minutes >= 720 && minutes < 750) { bar.break_seconds = 300; bar.idle_seconds = 0; }
    if (minutes >= 1080 && minutes < 1110) { bar.paused_seconds = 300; bar.idle_seconds = 0; }
    bar.total_seconds = bar.work_seconds + bar.break_seconds + bar.idle_seconds + bar.paused_seconds;
    bar.dominant = ['work', 'break', 'paused', 'idle'].find((id) => bar[`${id}_seconds`] > 0) || '';
    return bar;
  }),
};

const server = http.createServer((req, res) => {
  const url = new URL(req.url, 'http://x');
  const send = (v, type = 'application/json') => { res.writeHead(200, { 'Content-Type': type }); res.end(type === 'application/json' ? JSON.stringify(v) : v); };
  if (url.pathname === '/api/status') return send(status);
  if (url.pathname === '/api/stats') return send(stats);
  if (url.pathname === '/api/app-usage') return send(usage);
  if (url.pathname === '/api/app-timeline') return send(timeline);
  if (url.pathname === '/api/config' || url.pathname === '/api/locale') return send({ ok: true, locale: 'zh-CN' });
  let file = url.pathname === '/' ? '/index.html' : url.pathname;
  const full = path.join(dir, file);
  if (!full.startsWith(dir) || !fs.existsSync(full)) { res.writeHead(404); return res.end('nope'); }
  res.writeHead(200, { 'Content-Type': types[path.extname(full)] || 'application/octet-stream' });
  res.end(fs.readFileSync(full, 'utf8'));
});

const run = (route) => new Promise((resolve, reject) => {
  const profile = fs.mkdtempSync(path.join(process.env.TEMP || '/tmp', 'sr-smoke-'));
  const child = spawn(edge, ['--headless=new', '--disable-gpu', `--user-data-dir=${profile}`,
    '--virtual-time-budget=5000', '--dump-dom', `http://127.0.0.1:${server.address().port}/${route}`]);
  let out = '';
  child.stdout.on('data', d => { out += d; });
  child.on('error', reject);
  child.on('close', () => { fs.rmSync(profile, { recursive: true, force: true }); resolve(out); });
});

await new Promise(r => server.listen(0, '127.0.0.1', r));
let failed = false;
const check = (name, dom, probes) => {
  for (const [desc, re] of probes) {
    if (!re.test(dom)) {
      failed = true;
      const anchor = desc.includes('status') ? 'statusChip' : desc.includes('form') ? 'remind_after_minutes' : desc.includes('stats') ? 'statsDays' : null;
      const at = anchor ? dom.indexOf(anchor) : -1;
      const excerpt = at >= 0 ? dom.slice(Math.max(0, at - 80), at + 260).replace(/\s+/g, ' ') : '';
      console.log(`FAIL ${name}: ${desc}${excerpt ? `\n     …${excerpt}…` : ''}`);
    } else console.log(`ok   ${name}: ${desc}`);
  }
};
try {
  const overview = await run('');
  check('overview', overview, [
    ['status chip rendered', /id="statusChip"[^>]*>计时中</],
    ['remaining clock filled', /id="remainingValue" class="display">19:40</],
    ['stats summary', /id="statsWorkValue">52m/],
    ['today ribbon drawn', /class="wave-canvas"/],
    ['ribbon meta', /class="wave-meta"/],
    ['nav marks overview', /data-nav="overview" aria-current="page"/],
    ['no error toast', /id="message"[^>]*hidden/],
  ]);

  const apps = await run('#apps');
  check('apps', apps, [
    ['apps page visible', /data-page="apps"[^>]*aria-labelledby="appsTitle"(?! hidden)/],
    ['ranked rows', /Visual Studio Code/],
    ['timeline legend', /id="timelineLegend"[\s\S]{0,400}Visual Studio Code/],
    ['timeline segments drawn', /id="appTimeline"[\s\S]{0,600}class="seg/],
    ['other pages hidden', /data-page="overview"[^>]*hidden/],
  ]);

  const settings = await run('#settings');
  check('settings', settings, [
    ['settings visible', /data-page="settings"(?! hidden)/],
    ['form ready (not inert)', /<form id="configForm">/],
    ['form fields present', /name="remind_after_minutes"[^>]*required/],
    ['save disabled until edit', /id="saveButton"[^>]*disabled/],
    ['language pressed', /data-lang="zh"[^>]*aria-pressed="true"/],
  ]);
} finally {
  server.close();
}
console.log(failed ? 'UI SMOKE FAILED' : 'UI SMOKE OK');
process.exit(failed ? 1 : 0);
