'use strict';

const byId = id => document.getElementById(id);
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
async function request(path, body) {
  const options = body === undefined ? {} : {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(body)};
  const response = await fetch(path, options);
  if (!response.ok) {
    const detail = await response.json().catch(() => ({}));
    throw new Error(detail.error || `${response.status} ${response.statusText}`);
  }
  return response.json();
}
function report(error) { setMessage(error.message || String(error), 'error'); }
function route() {
  const hash = location.hash.slice(1);
  page = ['apps','settings'].includes(hash) ? hash : 'overview';
  for (const section of document.querySelectorAll('[data-page]')) section.hidden = section.dataset.page !== page;
  for (const link of document.querySelectorAll('[data-nav]')) {
    if (link.dataset.nav === page) link.setAttribute('aria-current', 'page');
    else link.removeAttribute('aria-current');
  }
  byId('pageName').textContent = t(page);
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
  byId('settingsHint').textContent = t(formDirty ? 'unsaved' : 'saveHint');
  byId('saveButton').disabled = !snapshot || !formDirty;
}
function updateBreakTimer() {
  if (!breakEndsAt) return;
  byId('breakTimer').textContent = formatClock(Math.max(0, Math.ceil((breakEndsAt - Date.now()) / 1000)));
}
function renderStatus(data) {
  snapshot = data;
  const today = new Date();
  byId('todayDate').textContent = today.toLocaleDateString(document.documentElement.lang, {month:'short', day:'numeric', weekday:'short'});
  byId('remainingValue').textContent = formatClock(data.remaining_seconds);
  byId('accumulatedValue').textContent = formatDuration(data.accumulated_seconds);
  byId('idleValue').textContent = formatDuration(data.idle_accumulated_seconds);
  const chip = byId('statusChip');
  chip.textContent = messages[currentLang]?.status?.[data.status] || data.status;
  chip.className = `badge status-chip ${data.status}`;
  byId('version').textContent = data.version;
  byId('version').classList.toggle('has-update', Boolean(data.has_update));
  const stopped = data.paused || data.on_break;
  byId('heroResumeButton').hidden = !stopped;
  byId('heroPauseButton').hidden = stopped;
  byId('heroPauseButton').disabled = !!stopped;
  byId('heroBreakButton').disabled = !!data.on_break;
  byId('breakCard').hidden = !data.on_break;
  breakEndsAt = Date.parse(data.break_ends_at) || 0;
  byId('breakTimer').hidden = !breakEndsAt;
  byId('breakTimer').textContent = '00:00';
  updateBreakTimer();
  byId('notifyError').hidden = !data.notification_error;
  if (data.notification_error) {
    const raw = data.notification_error.toLowerCase();
    const key = [['timed out','notifyTimeout'],['shortcut','notifyShortcutFailed'],['powershell failed','notifyPowershellFailed'],['class not registered','notifyComFailed']].find(([token]) => raw.includes(token))?.[1];
    byId('notifyError').textContent = key ? t(key) : `${t('notifyUnknownError')}: ${data.notification_error}`;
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
  const data = await request('/api/status');
  if (token === statusRequest) renderStatus(data);
}
async function refreshStats() {
  const token = ++statsRequest;
  const data = await request(`/api/stats?range=${currentRange}`);
  if (token === statsRequest && page === 'overview') renderStats(data);
}
async function refreshPage() {
  if (page === 'apps') await refreshAppUsage();
  if (page === 'overview') await refreshStats();
}
async function runAction(action, key) {
  const data = await request('/api/action', {action});
  ++statusRequest;
  renderStatus(data);
  setMessage(t(key));
  await refreshStats();
}
form.addEventListener('input', () => { formDirty = true; updateFormHint(); });
form.addEventListener('submit', async event => {
  event.preventDefault();
  if (!snapshot || !formDirty) return;
  const payload = {record_window_titles:snapshot.record_window_titles};
  for (const field of settingsFields) {
    payload[field.name] = field.type === 'checkbox' ? field.checked : field.type === 'number' ? field.valueAsNumber : field.value.trim();
  }
  form.inert = true;
  try {
    await request('/api/config', payload);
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
    const data = await request('/api/locale', {locale:button.dataset.lang});
    currentLang = data.locale.startsWith('en') ? 'en' : 'zh';
    applyLanguage();
    if (snapshot) renderStatus(snapshot);
    await refreshPage();
  } catch (error) { report(error); }
};
byId('heroPauseButton').onclick = () => runAction('pause','msgPaused').catch(report);
byId('heroResumeButton').onclick = () => runAction('resume','msgResumed').catch(report);
byId('heroBreakButton').onclick = () => runAction('break','msgBreakStarted').catch(report);
byId('testButton').onclick = () => request('/api/test-notification', {}).then(() => setMessage(t('msgSent'))).catch(report);
byId('refreshButton').onclick = () => Promise.all([refresh(),refreshPage()]).then(() => setMessage(t('msgRefreshed'))).catch(report);
window.addEventListener('hashchange', () => { route(); if (snapshot) refreshPage().catch(report); });

// Frameless window: the page owns the title bar. Inside WebView2 the host
// handles drag and caption buttons; in a plain browser there is a native frame.
const inWebview = Boolean(window.chrome?.webview?.postMessage);
const postToHost = message => window.chrome.webview.postMessage(message);
if (inWebview) document.body.classList.add('in-webview');
for (const button of document.querySelectorAll('[data-win]')) {
  button.onclick = () => postToHost(button.dataset.win);
}
for (const region of document.querySelectorAll('[data-drag]')) {
  region.addEventListener('pointerdown', event => {
    if (!inWebview || event.button !== 0) return;
    const control = event.target.closest('[data-win], button, a');
    if (control && control !== region) return;
    postToHost('drag');
  });
  // Double-click on a caption toggles maximize, as it does on a native one.
  region.addEventListener('dblclick', event => {
    if (!inWebview || event.target !== region) return;
    postToHost('maximize');
  });
}
async function boot() {
  form.inert = true;
  [messages.zh,messages.en] = await Promise.all(['zh','en'].map(lang => request(`/locales/${lang}.json`)));
  const data = await request('/api/status');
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
boot().catch(error => { form.inert = false; report(error); });
