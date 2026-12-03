(() => {
  'use strict';

  // The day as a stepped ribbon: each 5-minute bucket sits on the row of its
  // dominant state, joined by a gradient where neighbours change level.
  const stateOrder = ['paused', 'break', 'idle', 'work'];

  function element(tag, className, text) {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined) node.textContent = text;
    return node;
  }

  function stateColors() {
    const styles = getComputedStyle(document.documentElement);
    return Object.fromEntries(stateOrder.map((id) => [id, styles.getPropertyValue(`--state-${id}`).trim()]));
  }

  function slotTime(slot) {
    const minutes = Math.max(0, slot) * 5;
    return `${String(Math.floor(minutes / 60)).padStart(2, '0')}:${String(minutes % 60).padStart(2, '0')}`;
  }

  function buildSegments(bars) {
    const segments = [];
    let current = null;
    bars.forEach((bar, index) => {
      const state = bar.dominant || '';
      if (!state || count(bar.total_seconds) <= 0) {
        current = null;
        return;
      }
      if (!current || current.state !== state || current.end !== index - 1) {
        current = { start: index, end: index, state, level: Math.max(0, stateOrder.indexOf(state)),
          work_seconds: 0, break_seconds: 0, idle_seconds: 0, paused_seconds: 0 };
        segments.push(current);
      }
      current.end = index;
      for (const id of stateOrder) current[`${id}_seconds`] += count(bar[`${id}_seconds`]);
    });
    return segments;
  }

  function count(value) {
    const n = Number(value);
    return Number.isSafeInteger(n) && n > 0 ? n : 0;
  }

  function roundedRect(ctx, x0, y0, x1, y1, radius) {
    const r = Math.max(0, Math.min(radius, (x1 - x0) / 2, (y1 - y0) / 2));
    ctx.beginPath();
    ctx.moveTo(x0, y0 + r);
    ctx.lineTo(x0, y1 - r);
    ctx.quadraticCurveTo(x0, y1, x0 + r, y1);
    ctx.lineTo(x1 - r, y1);
    ctx.quadraticCurveTo(x1, y1, x1, y1 - r);
    ctx.lineTo(x1, y0 + r);
    ctx.quadraticCurveTo(x1, y0, x1 - r, y0);
    ctx.lineTo(x0 + r, y0);
    ctx.quadraticCurveTo(x0, y0, x0, y0 + r);
    return r;
  }

  // Renders into `root` and returns the canvas so callers can redraw on resize.
  function renderWave(root, bars, tooltipFor) {
    const segments = buildSegments(bars);
    if (!segments.length) return null;

    const wrap = element('div', 'wave-wrap');
    const canvas = element('canvas', 'wave-canvas');
    const tooltip = element('div', 'wave-tooltip');
    wrap.append(canvas, tooltip);
    root.append(wrap);

    const meta = element('div', 'wave-meta');
    const filled = bars.map((bar, index) => ({ index, total: count(bar.total_seconds) })).filter((bar) => bar.total > 0);
    for (const [label, value] of [
      [t('todayStart'), filled.length ? slotTime(filled[0].index) : '00:00'],
      [t('todayEnd'), filled.length ? slotTime(filled[filled.length - 1].index + 1) : '24:00'],
    ]) {
      const cell = element('div');
      cell.append(element('span', '', label), element('strong', '', value));
      meta.append(cell);
    }
    root.append(meta);

    const colors = stateColors();
    const label = (state) => t(`stats${state[0].toUpperCase()}${state.slice(1)}`) || state;
    const regions = [];
    let width = 0;
    let height = 0;

    function draw() {
      const dpr = window.devicePixelRatio || 1;
      width = Math.max(320, wrap.clientWidth);
      height = 232;
      canvas.width = Math.floor(width * dpr);
      canvas.height = Math.floor(height * dpr);
      canvas.style.width = `${width}px`;
      canvas.style.height = `${height}px`;
      const ctx = canvas.getContext('2d');
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, width, height);

      const axisHeight = 24;
      const plotTop = 12;
      const plotHeight = height - plotTop - axisHeight;
      const levels = Math.max(1, Math.max(...segments.map((segment) => segment.level)) + 1);
      const rowHeight = plotHeight / levels;
      const radius = Math.min(10, rowHeight / 4);
      const xStep = width / bars.length;
      const top = (level) => plotTop + level * rowHeight + radius;
      const bottom = (level) => top(level) + rowHeight - 2 * radius;
      regions.length = 0;

      segments.forEach((segment, index) => {
        const x0 = segment.start * xStep;
        const x1 = (segment.end + 1) * xStep;
        const y0 = top(segment.level);
        const y1 = bottom(segment.level);
        const fill = colors[segment.state] || colors.work;
        ctx.save();
        roundedRect(ctx, x0, y0, x1, y1, radius);
        ctx.lineWidth = 2;
        ctx.strokeStyle = fill;
        ctx.fillStyle = fill;
        ctx.fill();
        ctx.restore();
        regions.push({ x: x0, y: y0, w: Math.max(1, x1 - x0), h: Math.max(1, y1 - y0), segment, color: fill });

        const next = segments[index + 1];
        if (!next || next.level === segment.level || next.start !== segment.end + 1) return;
        const nextColor = colors[next.state] || colors.work;
        const down = segment.level > next.level;
        const fromY = down ? top(segment.level) : bottom(segment.level);
        const toY = down ? bottom(next.level) : top(next.level);
        const lineX = next.start * xStep;
        const gradient = ctx.createLinearGradient(lineX, fromY, lineX, toY);
        gradient.addColorStop(0, fill);
        gradient.addColorStop(1, nextColor);
        const r = Math.max(radius, 2);
        const s = down ? -r : r;
        const e = down ? r : -r;
        ctx.save();
        ctx.beginPath();
        ctx.lineWidth = 2;
        ctx.strokeStyle = gradient;
        ctx.moveTo(lineX, fromY + s);
        ctx.quadraticCurveTo(lineX, fromY, lineX - r, fromY);
        ctx.quadraticCurveTo(lineX, fromY, lineX, fromY - s);
        ctx.lineTo(lineX, toY - e);
        ctx.quadraticCurveTo(lineX, toY, lineX + r, toY);
        ctx.quadraticCurveTo(lineX, toY, lineX, toY + e);
        ctx.closePath();
        ctx.fillStyle = gradient;
        ctx.fill();
        ctx.restore();
      });

      // Hour ticks along the baseline.
      ctx.save();
      ctx.fillStyle = styles().muted;
      ctx.font = '10px "Segoe UI", sans-serif';
      ctx.textAlign = 'center';
      for (let hour = 0; hour <= 24; hour += 3) {
        const x = (hour / 24) * width;
        ctx.globalAlpha = hour % 6 === 0 ? 0.9 : 0.5;
        ctx.fillText(`${String(hour).padStart(2, '0')}:00`, hour === 0 ? 14 : hour === 24 ? width - 14 : x, height - 7);
      }
      ctx.restore();
    }

    function styles() {
      const s = getComputedStyle(document.documentElement);
      return { muted: s.getPropertyValue('--text-muted').trim() || '#8a8f98' };
    }

    function hit(event) {
      const rect = canvas.getBoundingClientRect();
      const x = event.clientX - rect.left;
      const y = event.clientY - rect.top;
      return regions.find((region) => x >= region.x && x <= region.x + region.w && y >= region.y && y <= region.y + region.h);
    }

    function show(region, event) {
      const detail = label(region.segment.state);
      const start = slotTime(region.segment.start);
      const end = slotTime(region.segment.end + 1);
      tooltip.replaceChildren();
      tooltip.append(element('div', 'wave-tooltip-title', `${start} – ${end}`));
      tooltip.append(row(region.color, detail, formatDuration(region.segment[`${region.segment.state}_seconds`])));
      for (const id of stateOrder) {
        if (id === region.segment.state) continue;
        const seconds = count(region.segment[`${id}_seconds`]);
        if (seconds) tooltip.append(row(colors[id], label(id), formatDuration(seconds)));
      }
      tooltip.classList.add('visible');
      const rect = wrap.getBoundingClientRect();
      const left = Math.min(Math.max(8, event.clientX - rect.left + 12), Math.max(8, rect.width - tooltip.offsetWidth - 8));
      const top = Math.max(8, event.clientY - rect.top - tooltip.offsetHeight - 12);
      tooltip.style.left = `${left}px`;
      tooltip.style.top = `${top}px`;
      tooltipFor?.(region);
    }

    function row(color, text, value) {
      const line = element('div', 'wave-tooltip-row');
      line.append(element('span', 'wave-tooltip-dot'), element('span', '', `${text}: ${value}`));
      line.firstChild.style.background = color;
      return line;
    }

    canvas.addEventListener('mousemove', (event) => {
      const region = hit(event);
      if (!region) { tooltip.classList.remove('visible'); tooltipFor?.(null); return; }
      show(region, event);
    });
    canvas.addEventListener('mouseleave', () => { tooltip.classList.remove('visible'); tooltipFor?.(null); });

    draw();
    return { redraw: draw };
  }

  window.renderWave = renderWave;
})();
