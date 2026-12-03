'use strict';

const byId = id => document.getElementById(id);
// A missing element must not take the page down; the guard keeps a stale
// build from turning one renamed id into a blank window.
const setText = (id, value) => {
  const node = byId(id);
  if (node) node.textContent = value;
};
const form = byId('configForm');
const settingsFields = [...form.querySelectorAll('[name]')];
const rangeButtons = [...document.querySelectorAll('[data-range]')];
const statsDays = byId('statsDays');
const statsHoverInfo = byId('statsHoverInfo');
const messages = {};
let currentLang = 'zh';
let currentRange = 'today';
let page = 'overview';
let snapshot = null;
let formDirty = false;
let breakEndsAt = 0;
let messageTimer;
let statusRequest = 0;
let statsRequest = 0;

const systemTheme = window.matchMedia('(prefers-color-scheme: dark)');
let currentTheme = 'system';
function applyTheme(theme) {
  currentTheme = ['system', 'dark', 'light'].includes(theme) ? theme : 'system';
  const resolved = currentTheme === 'system' ? (systemTheme.matches ? 'dark' : 'light') : currentTheme;
  const root = document.documentElement;
  root.dataset.theme = currentTheme;
  root.dataset.bsTheme = resolved;
  document.querySelector('meta[name="color-scheme"]').content = resolved;
  if (snapshot) {
    if (page === 'overview') window.redrawWave?.();
    if (inTauri) window.__TAURI__.core.invoke('show_main_window', { theme: resolved }).catch(() => {});
  }
}
systemTheme.addEventListener('change', () => {
  if (currentTheme === 'system') applyTheme('system');
});

function t(key) { return messages[currentLang]?.[key] ?? key; }
function formatClock(value) {
  const seconds = Math.max(0, Math.floor(Number(value) || 0));
  return `${String(Math.floor(seconds / 60)).padStart(2, '0')}:${String(seconds % 60).padStart(2, '0')}`;
}
function formatDuration(value) {
  const s = Math.max(0, Math.floor(Number(value) || 0));
  const h = Math.floor(s / 3600), m = Math.floor(s / 60) % 60;
  if (h) return `${h}h ${String(m).padStart(2, '0')}m`;
  return m ? `${m}m ${s % 60}s` : `${s}s`;
}
function setMessage(text, type = '') {
  const message = byId('message');
  message.textContent = text;
  message.classList.toggle('error', type === 'error');
  message.hidden = !text;
  clearTimeout(messageTimer);
  messageTimer = setTimeout(() => { message.hidden = true; }, type === 'error' ? 9000 : 4500);
}
let inTauri = false;
async function controlCenterRequest(path, body) {
  if (!inTauri) throw new Error('The control center is available only in the desktop application.');
  const result = await window.__TAURI__.core.invoke('control_center_request', {
    request: {
      method: body === undefined ? 'GET' : 'POST',
      path,
      body: body === undefined ? null : body,
    },
  });
  if (result.status < 200 || result.status >= 300) {
    const detail = result.body && typeof result.body === 'object' ? result.body : {};
    throw new Error(detail.error || (typeof result.body === 'string' ? result.body : `Desktop request failed (${result.status})`));
  }
  return result.body;
}
window.controlCenterRequest = controlCenterRequest;
function report(error) { setMessage(error.message || String(error), 'error'); }
function route() {
  const hash = location.hash.slice(1);
  page = ['apps','settings'].includes(hash) ? hash : 'overview';
  for (const section of document.querySelectorAll('[data-page]')) section.hidden = section.dataset.page !== page;
  for (const link of document.querySelectorAll('[data-nav]')) {
    if (link.dataset.nav === page) link.setAttribute('aria-current', 'page');
    else link.removeAttribute('aria-current');
  }
  setText('pageName', t(page));
  byId('content').scrollTop = 0;
}
function applyLanguage() {
  document.documentElement.lang = currentLang === 'zh' ? 'zh-CN' : 'en';
  for (const el of document.querySelectorAll('[data-i18n]')) el.textContent = t(el.dataset.i18n);
  for (const el of document.querySelectorAll('[data-label]')) {
    el.setAttribute('aria-label', t(el.dataset.label));
    if (el.tagName === 'BUTTON') el.title = t(el.dataset.label);
  }
  for (const button of document.querySelectorAll('[data-lang]')) button.setAttribute('aria-pressed', button.dataset.lang === currentLang);
  byId('pageName').textContent = t(page);
  updateFormHint();
}
function updateFormHint() {
  setText('settingsHint', t(formDirty ? 'unsaved' : 'saveHint'));
  byId('saveButton').disabled = !snapshot || !formDirty;
}
function updateBreakTimer() {
  if (!breakEndsAt) return;
  setText('breakTimer', formatClock(Math.max(0, Math.ceil((breakEndsAt - Date.now()) / 1000))));
}
function renderStatus(data) {
  snapshot = data;
  if (!formDirty) applyTheme(data.theme);
  const today = new Date();
  setText('todayDate', today.toLocaleDateString(document.documentElement.lang, {month:'short', day:'numeric', weekday:'short'}));
  setText('remainingValue', formatClock(data.remaining_seconds));
  setText('accumulatedValue', formatDuration(data.accumulated_seconds));
  setText('idleValue', formatDuration(data.idle_accumulated_seconds));
  const chip = byId('statusChip');
  chip.textContent = messages[currentLang]?.status?.[data.status] || data.status;
  chip.className = `badge status-chip ${data.status}`;
  setText('version', data.version);
  byId('version').classList.toggle('has-update', Boolean(data.has_update));
  const stopped = data.paused || data.on_break;
  byId('heroResumeButton').hidden = !stopped;
  byId('heroPauseButton').hidden = stopped;
  byId('heroPauseButton').disabled = !!stopped;
  byId('heroBreakButton').disabled = !!data.on_break;
  byId('breakCard').hidden = !data.on_break;
  breakEndsAt = Date.parse(data.break_ends_at) || 0;
  byId('breakTimer').hidden = !breakEndsAt;
  setText('breakTimer', '00:00');
  updateBreakTimer();
  byId('notifyError').hidden = !data.notification_error;
  if (data.notification_error) {
    const raw = data.notification_error.toLowerCase();
    const key = [['timed out','notifyTimeout'],['shortcut','notifyShortcutFailed'],['powershell failed','notifyPowershellFailed'],['class not registered','notifyComFailed']].find(([token]) => raw.includes(token))?.[1];
    setText('notifyError', key ? t(key) : `${t('notifyUnknownError')}: ${data.notification_error}`);
  }
  if (!formDirty) {
    for (const field of settingsFields) {
      if (field.type === 'checkbox') field.checked = Boolean(data[field.name]);
      else field.value = data[field.name] ?? '';
    }
  }
  form.inert = false;
  updateFormHint();
}
async function refresh() {
  const token = ++statusRequest;
  const data = await controlCenterRequest('/api/status');
  if (token === statusRequest) renderStatus(data);
}
async function refreshStats() {
  const token = ++statsRequest;
  const data = await controlCenterRequest(`/api/stats?range=${currentRange}`);
  if (token === statsRequest && page === 'overview') renderStats(data);
}
async function refreshPage() {
  if (page === 'apps') await refreshAppUsage();
  if (page === 'overview') await refreshStats();
}
async function runAction(action, key) {
  const data = await controlCenterRequest('/api/action', {action});
  ++statusRequest;
  renderStatus(data);
  setMessage(t(key));
  await refreshStats();
}
form.addEventListener('input', () => {
  formDirty = true;
  applyTheme(byId('theme').value);
  updateFormHint();
});
form.addEventListener('submit', async event => {
  event.preventDefault();
  if (!snapshot || !formDirty) return;
  const payload = {record_window_titles:snapshot.record_window_titles};
  for (const field of settingsFields) {
    payload[field.name] = field.type === 'checkbox' ? field.checked : field.type === 'number' ? field.valueAsNumber : field.value.trim();
  }
  form.inert = true;
  try {
    await controlCenterRequest('/api/config', payload);
    formDirty = false;
    updateFormHint();
    setMessage(t('msgSaved'));
    await refresh();
  } catch (error) { report(error); } finally { form.inert = false; }
});
for (const button of rangeButtons) button.onclick = () => {
  currentRange = button.dataset.range;
  for (const item of rangeButtons) item.setAttribute('aria-pressed', item === button);
  refreshStats().catch(report);
};
for (const button of document.querySelectorAll('[data-lang]')) button.onclick = async () => {
  try {
    const data = await controlCenterRequest('/api/locale', {locale:button.dataset.lang});
    currentLang = data.locale.startsWith('en') ? 'en' : 'zh';
    applyLanguage();
    if (snapshot) renderStatus(snapshot);
    await refreshPage();
  } catch (error) { report(error); }
};
byId('heroPauseButton').onclick = () => runAction('pause','msgPaused').catch(report);
byId('heroResumeButton').onclick = () => runAction('resume','msgResumed').catch(report);
byId('heroBreakButton').onclick = () => runAction('break','msgBreakStarted').catch(report);
byId('testButton').onclick = () => controlCenterRequest('/api/test-notification', {}).then(() => setMessage(t('msgSent'))).catch(report);
byId('refreshButton').onclick = () => Promise.all([refresh(),refreshPage()]).then(() => setMessage(t('msgRefreshed'))).catch(report);
window.addEventListener('hashchange', () => { route(); if (snapshot) refreshPage().catch(report); });

// Frameless window: the embedded Tauri page owns the title bar and uses the
// desktop bridge for data. No browser or WebView HTTP endpoint is provided.
inTauri = Boolean(window.__TAURI__?.window);
if (inTauri) document.body.classList.add('in-webview');

const tauriWindow = () => (inTauri ? window.__TAURI__.window.getCurrentWindow() : null);

const windowCommands = {
  minimize: win => win.minimize(),
  maximize: win => win.toggleMaximize(),
  close: win => win.close(),
};

for (const button of document.querySelectorAll('[data-win]')) {
  button.onclick = () => {
    const win = tauriWindow();
    if (win) windowCommands[button.dataset.win]?.(win);
  };
}

// Tauri drags the window natively from elements with data-tauri-drag-region
// and owns double-click maximizing; no synthetic pointer events are needed.

// Reveal the shell only after the page has rendered, so the window never
// appears as an empty frame. The frontend calls this once it is ready.
async function revealShell() {
  if (!inTauri) return;
  try {
    await window.__TAURI__.core.invoke('show_main_window', {
      theme: document.documentElement.dataset.bsTheme,
    });
  } catch (error) {
    window.__srErrors.push('SHOW ' + (error?.stack || error));
  }
}
async function boot() {
  form.inert = true;
  [messages.zh,messages.en] = await Promise.all(['zh','en'].map(lang => controlCenterRequest(`/locales/${lang}.json`)));
  const data = await controlCenterRequest('/api/status');
  currentLang = data.locale?.startsWith('en') ? 'en' : 'zh';
  route();
  applyLanguage();
  renderStatus(data);
  setInterval(updateBreakTimer, 1000);
  setInterval(() => { if (!document.hidden) refresh().catch(report); }, 2000);
  setInterval(() => { if (!document.hidden && page === 'overview') refreshStats().catch(report); }, 60000);
  setInterval(() => { if (!document.hidden && page === 'apps') refreshAppUsage().catch(report); }, 30000);
  await refreshPage();
}
// Page errors are surfaced in the toast so a failure is never silent.
window.__srErrors = [];
function showErrors() {
  if (!window.__srErrors.length) return;
  setMessage(window.__srErrors.slice(-1)[0].split('\n').slice(0, 3).join(' · '), 'error');
}
window.addEventListener('error', event => {
  window.__srErrors.push((event.error && event.error.stack) || event.message);
  showErrors();
});
window.addEventListener('unhandledrejection', event => {
  window.__srErrors.push('REJECT ' + ((event.reason && event.reason.stack) || event.reason));
  showErrors();
});
window.__srReady = true;
boot().catch(error => {
  form.inert = false;
  window.__srErrors.push('BOOT ' + (error.stack || error));
  report(error);
}).finally(revealShell);
