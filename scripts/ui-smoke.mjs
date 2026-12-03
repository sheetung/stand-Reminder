// Headless smoke test for the embedded control center. It mocks Tauri's IPC;
// no product HTTP service is started. No screenshots — dump-dom only.
import fs from 'node:fs';
import path from 'node:path';
import { spawn } from 'node:child_process';

const dir = path.resolve(process.argv[2] || 'internal/web');
const edge = 'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe';
const testDir = fs.mkdtempSync(path.join(process.env.TEMP || '/tmp', 'sr-ui-page-'));
for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
  if (entry.isDirectory() || /\.(?:html|css|js)$/.test(entry.name)) fs.cpSync(path.join(dir, entry.name), path.join(testDir, entry.name), { recursive: true });
}
const pagePath = path.join(testDir, 'index.html');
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

const mock = `<script>
window.__TAURI__ = {
  window: { getCurrentWindow: () => ({ minimize(){}, toggleMaximize(){}, close(){} }) },
  core: { invoke: async (command, args) => {
    if (command === 'show_main_window') return null;
    if (command !== 'control_center_request') throw new Error('Unknown command: ' + command);
    const request = args.request;
    const url = new URL(request.path, 'app://desktop');
    const routes = {
      '/api/status': ${JSON.stringify(status)},
      '/api/stats': ${JSON.stringify(stats)},
      '/api/app-usage': ${JSON.stringify(usage)},
      '/api/app-timeline': ${JSON.stringify(timeline)},
    };
    let body = routes[url.pathname];
    if (url.pathname === '/api/config' || url.pathname === '/api/locale') body = { ok: true, locale: 'zh-CN' };
    if (url.pathname === '/api/action') body = routes['/api/status'];
    if (url.pathname === '/api/test-notification') body = { message: 'notification sent' };
    if (url.pathname.startsWith('/locales/')) {
      const response = await fetch(new URL(url.pathname.slice(1), location.href));
      body = await response.json();
    }
    return body === undefined ? { status: 404, body: { error: 'not found' } } : { status: 200, body };
  } },
};
</script>`;

function testPage(route) {
  const target = pagePath;
  const html = fs.readFileSync(path.join(dir, 'index.html'), 'utf8').replace('<head>', '<head>' + mock);
  fs.writeFileSync(target, html);
  return { url: 'file:///' + target.replaceAll('\\\\', '/') + route };
}

const run = route => runThemed(route, 'dark', false);

async function runThemed(route, scheme, verifyTheme = true) {
  const profile = fs.mkdtempSync(path.join(process.env.TEMP || '/tmp', 'sr-theme-'));
  const probe = path.join(profile, 'DevToolsActivePort');
  const child = spawn(edge, ['--headless=new', '--disable-gpu', '--allow-file-access-from-files', '--remote-debugging-port=0',
    `--user-data-dir=${profile}`, 'about:blank']);
  let socket;
  try {
    let endpoint;
    for (let i = 0; i < 50; i++) {
      try {
        if (fs.existsSync(probe)) {
          const port = fs.readFileSync(probe, 'utf8').split('\n')[0];
          const pages = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json();
          endpoint = pages.find(target => target.type === 'page')?.webSocketDebuggerUrl;
        }
      } catch {}
      if (endpoint) break;
      await new Promise(resolve => setTimeout(resolve, 100));
    }
    if (!endpoint) throw new Error('headless Edge DevTools endpoint unavailable');
    socket = new WebSocket(endpoint);
    await new Promise((resolve, reject) => { socket.onopen = resolve; socket.onerror = reject; });
    let nextID = 0;
    const pending = new Map();
    socket.onmessage = event => {
      const message = JSON.parse(event.data);
      if (message.id) { pending.get(message.id)?.(message); pending.delete(message.id); }
    };
    const call = (method, params = {}) => new Promise(resolve => {
      const id = ++nextID;
      pending.set(id, resolve);
      socket.send(JSON.stringify({ id, method, params }));
    });
    await call('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: scheme }] });
    await call('Page.navigate', { url: testPage(route).url });
    let ready = false;
    for (let i = 0; i < 50; i++) {
      const probe = await call('Runtime.evaluate', { expression: route === '#apps'
        ? `document.querySelector('#appUsageList')?.children.length > 0`
        : `document.querySelector('#statusChip')?.textContent === '计时中'`, returnByValue: true });
      if (probe.result.result.value) { ready = true; break; }
      await new Promise(resolve => setTimeout(resolve, 100));
    }
    if (!ready) {
      throw new Error('page did not finish IPC loading');
    }
    const before = await call('Runtime.evaluate', { expression: 'document.documentElement.outerHTML', returnByValue: true });
    if (!verifyTheme) return before.result.result.value;
    const forced = scheme === 'dark' ? 'light' : 'dark';
    await call('Runtime.evaluate', { expression: `document.getElementById('theme').value = '${forced}'; document.getElementById('theme').dispatchEvent(new Event('input', {bubbles:true}));` });
    const selected = await call('Runtime.evaluate', { expression: `document.documentElement.dataset.bsTheme`, returnByValue: true });
    if (selected.result.result.value !== forced) throw new Error(`manual ${forced} selection was not applied`);
    await call('Runtime.evaluate', { expression: `document.getElementById('theme').value = 'system'; document.getElementById('theme').dispatchEvent(new Event('input', {bubbles:true}));` });
    const opposite = scheme === 'dark' ? 'light' : 'dark';
    await call('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: opposite }] });
    await new Promise(resolve => setTimeout(resolve, 300));
    const changed = await call('Runtime.evaluate', { expression: `document.documentElement.dataset.bsTheme`, returnByValue: true });
    if (changed.result.result.value !== opposite) throw new Error(`system ${opposite} change was not applied`);
    return before.result.result.value;
  } finally {
    socket?.close();
    child.kill();
    await new Promise(resolve => child.once('close', resolve));
    fs.rmSync(profile, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
  }
}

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
    ['no chart error', !/charts-load-error/.test(apps) ? /./ : /$^/],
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
    ['theme selector present', /id="theme"[^>]*name="theme"/],
    ['follow system selected', /data-theme="system"/],
  ]);

  for (const scheme of ['dark', 'light']) {
    const themed = await runThemed('#settings', scheme);
    check(`theme ${scheme}`, themed, [
      [`resolves system as ${scheme}`, new RegExp(`data-theme="system" data-bs-theme="${scheme}"`)],
      ['theme selector selected', new RegExp(`id="theme"[^>]*name="theme"[^>]*>`)],
      ['no error toast', /id="message"[^>]*hidden/],
    ]);
  }
} finally {
  fs.rmSync(testDir, { recursive: true, force: true });
}
console.log(failed ? 'UI SMOKE FAILED' : 'UI SMOKE OK');
process.exit(failed ? 1 : 0);
