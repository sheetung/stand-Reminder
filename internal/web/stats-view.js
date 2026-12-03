(() => {
  'use strict';

  // Load as a classic script; resolve the control center's globals at render time.
  const series = [
    { id: 'work', label: 'statsWork' },
    { id: 'break', label: 'statsBreak' },
    { id: 'idle', label: 'statsIdle' },
    { id: 'paused', label: 'statsPaused' },
  ];
  const english = {
    statsChartToday: 'Activity by hour',
    statsChartDays: 'Activity by day',
    statsChartDuration: 'Recorded time',
    statsChartTime: 'Time',
    statsChartDate: 'Date',
    statsChartTable: 'View data table',
    statsChartNoTime: 'No activity time recorded in this range.',
  };
  const chinese = {
    statsChartToday: '每小时活动分布',
    statsChartDays: '每日活动分布',
    statsChartDuration: '记录时长',
    statsChartTime: '时段',
    statsChartDate: '日期',
    statsChartTable: '查看数据表',
    statsChartNoTime: '此时间范围内没有活动时长记录。',
  };
  let previous = null;

  function label(key) {
    const value = t(key);
    return value && value !== key ? value : (currentLang.startsWith('zh') ? chinese : english)[key] || key;
  }

  function element(tag, className, text) {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined) node.textContent = text;
    return node;
  }

  function count(value) {
    const n = Number(value);
    return Number.isSafeInteger(n) && n > 0 ? n : 0;
  }

  function total(values) {
    return values.reduce((sum, seconds) => sum + seconds, 0);
  }

  function clock(hour) {
    return `${String(hour).padStart(2, '0')}:00`;
  }

  function buildRows(bars, today, locale) {
    if (today) {
      // The API returns 288 five-minute buckets keyed 000–287. Summing them into
      // hours preserves every state's seconds without guessing order inside a bucket.
      const hours = Array.from({ length: 24 }, (_, hour) => ({
        key: String(hour), short: clock(hour), full: `${clock(hour)}–${clock(hour + 1)}`,
        values: series.map(() => 0),
      }));
      bars.forEach((bar) => {
        if (!bar || !/^\d{1,3}$/.test(String(bar.key))) return;
        const hour = hours[Math.floor(Number(bar.key) / 12)];
        if (!hour) return;
        series.forEach(({ id }, index) => { hour.values[index] += count(bar[`${id}_seconds`]); });
      });
      return hours;
    }

    // A daily key is a calendar date, not an instant. UTC keeps it from shifting
    // one day when formatted in a browser whose timezone differs from the host.
    const shortDate = new Intl.DateTimeFormat(locale, { timeZone: 'UTC', month: 'numeric', day: 'numeric' });
    const fullDate = new Intl.DateTimeFormat(locale, { timeZone: 'UTC', year: 'numeric', month: 'short', day: 'numeric' });
    return bars.filter(Boolean).map((bar) => {
      const key = String(bar.key || '');
      const date = /^\d{4}-\d{2}-\d{2}$/.test(key) ? new Date(`${key}T00:00:00Z`) : null;
      const validDate = date && Number.isFinite(date.getTime());
      return {
        key,
        short: validDate ? shortDate.format(date) : String(bar.label || key),
        full: validDate ? fullDate.format(date) : String(bar.label || key),
        values: series.map(({ id }) => count(bar[`${id}_seconds`])),
      };
    });
  }

  function axisScale(maximum) {
    const steps = [1, 2, 5, 10, 15, 20, 30, 45, 60, 120, 180, 300, 600, 900,
      1200, 1800, 2700, 3600, 7200, 10800, 14400, 21600, 28800, 43200, 86400];
    const step = steps.find((seconds) => Math.ceil(maximum / seconds) <= 4)
      || Math.ceil(maximum / (4 * 3600)) * 3600;
    const intervals = Math.ceil(maximum / step);
    return { step, intervals, ceiling: step * intervals };
  }

  function exactDuration(seconds) {
    // The host formatter may omit seconds from durations of an hour or more.
    const formatted = formatDuration(seconds);
    const remainder = seconds % 60;
    return remainder && seconds >= 3600 && !formatted.endsWith(`${remainder}s`)
      ? `${formatted} ${remainder}s` : formatted;
  }

  function tickText(seconds) {
    if (seconds === 0) return '0';
    const hours = Math.floor(seconds / 3600);
    const minutes = Math.floor((seconds % 3600) / 60);
    const rest = seconds % 60;
    return [hours && `${hours}h`, minutes && `${minutes}m`, rest && `${rest}s`].filter(Boolean).join(' ');
  }

  function buildTable(rows, titleID, columnLabel, names, open) {
    const details = element('details', 'sv-table-details');
    details.open = open;
    details.append(element('summary', '', label('statsChartTable')));
    const scroller = element('div', 'sv-table-scroll');
    scroller.tabIndex = 0;
    scroller.setAttribute('role', 'region');
    scroller.setAttribute('aria-label', label('statsChartTable'));
    const table = element('table', 'sv-table');
    table.setAttribute('aria-labelledby', titleID);
    const header = table.createTHead().insertRow();
    [columnLabel, ...names, label('statsChartDuration')].forEach((name) => {
      const cell = element('th', '', name);
      cell.scope = 'col';
      header.append(cell);
    });
    const body = table.createTBody();
    rows.forEach(({ full, values }) => {
      const row = body.insertRow();
      const cell = element('th', '', full);
      cell.scope = 'row';
      row.append(cell);
      [...values, total(values)].forEach((seconds) => {
        row.append(element('td', '', exactDuration(seconds)));
      });
    });
    scroller.append(table);
    details.append(scroller);
    return details;
  }

  function swatch(state, text) {
    const mark = element('span', 'sv-mark sv-key', text);
    mark.dataset.state = state;
    mark.setAttribute('aria-hidden', 'true');
    return mark;
  }

  function buildChart(rows, today, denseDates, maximum, state, names) {
    const { step, intervals, ceiling } = axisScale(maximum);
    const frame = element('div', 'sv-frame');
    const timeAxis = element('div', 'sv-time-axis');
    timeAxis.setAttribute('aria-hidden', 'true');
    const scroller = element('div', 'sv-plot-scroll');
    const plot = element('div', 'sv-plot');
    plot.style.setProperty('--sv-columns', rows.length);
    plot.classList.toggle('sv-today', today);
    plot.classList.toggle('sv-dates-sparse', !today && !denseDates);
    const bars = element('div', 'sv-bars');
    const grid = element('div', 'sv-grid');
    grid.setAttribute('aria-hidden', 'true');
    const xAxis = element('div', 'sv-x-axis');
    xAxis.setAttribute('aria-hidden', 'true');
    const tip = element('div', 'sv-tooltip');
    tip.hidden = true;
    tip.setAttribute('aria-hidden', 'true'); // The focused column's accessible name carries the same values.

    for (let index = 0; index <= intervals; index++) {
      const offset = `${index / intervals * 100}%`;
      const tick = element('span', 'sv-y-tick', tickText(index * step));
      tick.style.bottom = offset;
      timeAxis.append(tick);
      const line = element('div', index === 0 ? 'sv-gridline sv-baseline' : 'sv-gridline');
      line.style.bottom = offset;
      grid.append(line);
    }

    if (today) {
      for (let hour = 0; hour <= 24; hour += 4) {
        const tick = element('span', 'sv-hour-tick', clock(hour));
        tick.style.left = `${hour / 24 * 100}%`;
        xAxis.append(tick);
      }
    } else {
      rows.forEach(({ short }, index) => {
        if (denseDates && index !== rows.length - 1 && (index % 3 !== 0 || index === rows.length - 2)) return;
        const tick = element('span', 'sv-date-tick', short);
        tick.style.gridColumn = index + 1;
        xAxis.append(tick);
      });
    }

    // One direct label per state, on its largest segment if it has room. The
    // same glyph keys the state to its full name in the legend.
    const initials = names.map((name) => Array.from(name.trim())[0] || '');
    const largest = series.map((_, index) => rows.reduce((best, row) => row.values[index] > best.values[index] ? row : best));
    const totals = rows.map((row) => total(row.values));
    let selected = Math.max(0, rows.findIndex(({ key }) => key === state.selected));
    let hovered = -1;
    let focused = -1;
    let shown = -1;
    const buttons = rows.map((row, index) => {
      const button = element('button', 'sv-column');
      button.type = 'button';
      button.dataset.key = row.key;
      button.tabIndex = index === selected ? 0 : -1;
      button.setAttribute('aria-label', [row.full, `${label('statsChartDuration')} ${exactDuration(totals[index])}`,
        ...names.map((name, i) => `${name} ${exactDuration(row.values[i])}`)].join(', '));
      const stack = element('span', 'sv-stack');
      stack.setAttribute('aria-hidden', 'true');
      let bottom = 0;
      row.values.forEach((seconds, i) => {
        if (!seconds) return;
        const segment = element('span', 'sv-mark sv-segment');
        segment.dataset.state = series[i].id;
        segment.style.bottom = `${bottom / ceiling * 100}%`;
        segment.style.setProperty('--sv-size', `${seconds / ceiling * 100}%`);
        bottom += seconds;
        if (bottom === totals[index]) segment.classList.add('sv-segment-top');
        // A 2px surface gap separates stacked fills; clear 14px for the label.
        if (largest[i] === row && seconds / ceiling >= 0.2) segment.textContent = initials[i];
        stack.append(segment);
      });
      button.append(stack);
      bars.append(button);
      return button;
    });

    // The tooltip sits beside the hovered column so it never covers the bars.
    function place(index) {
      if (index < 0) return;
      const bounds = frame.getBoundingClientRect();
      const target = buttons[index].getBoundingClientRect();
      const width = tip.offsetWidth;
      const gap = 12;
      const right = target.right - bounds.left + gap;
      const left = target.left - bounds.left - width - gap;
      const flipped = right + width > bounds.width - 4 && left >= 4;
      tip.style.left = `${flipped ? left : Math.max(4, Math.min(right, bounds.width - width - 4))}px`;
      tip.style.top = `${Math.max(4, Math.min(target.top - bounds.top, bounds.height - tip.offsetHeight - 4))}px`;
    }

    function show(index) {
      if (index !== shown) {
        if (shown >= 0) buttons[shown].classList.remove('sv-current');
        shown = index;
        tip.hidden = index < 0;
        if (index < 0) return;
        buttons[index].classList.add('sv-current');
        const { full, values } = rows[index];
        const headline = element('div', 'sv-tip-head');
        headline.append(element('span', '', full), element('strong', '', exactDuration(totals[index])));
        const list = element('dl', 'sv-tip-list');
        series.forEach(({ id }, i) => {
          const name = element('dt');
          name.append(swatch(id, ''), names[i]);
          list.append(name, element('dd', '', exactDuration(values[i])));
        });
        tip.replaceChildren(headline, list);
      }
      place(index);
    }

    function select(index) {
      buttons[selected].tabIndex = -1;
      selected = index;
      buttons[selected].tabIndex = 0;
    }

    buttons.forEach((button, index) => {
      button.addEventListener('pointerenter', (event) => {
        if (event.pointerType === 'touch') return;
        hovered = index;
        show(index);
      });
      button.addEventListener('click', () => {
        if (document.activeElement !== button) button.focus();
        show(index);
      });
      button.addEventListener('focus', () => {
        select(index);
        focused = index;
        show(index);
      });
      button.addEventListener('blur', () => {
        focused = -1;
        if (shown !== -1) show(hovered);
      });
      button.addEventListener('keydown', (event) => {
        let next;
        if (event.key === 'ArrowLeft') next = Math.max(0, index - 1);
        else if (event.key === 'ArrowRight') next = Math.min(buttons.length - 1, index + 1);
        else if (event.key === 'Home') next = 0;
        else if (event.key === 'End') next = buttons.length - 1;
        else if (event.key === 'Escape') next = -1;
        else return;
        event.preventDefault();
        if (next < 0) show(-1);
        else buttons[next].focus();
      });
    });
    bars.addEventListener('pointerleave', () => {
      hovered = -1;
      show(focused);
    });
    scroller.addEventListener('scroll', () => {
      if (shown < 0) return;
      const target = buttons[shown].getBoundingClientRect();
      const viewport = scroller.getBoundingClientRect();
      show(target.right <= viewport.left || target.left >= viewport.right ? -1 : shown);
    }, { passive: true });

    const legend = element('ul', 'sv-legend');
    plot.dataset.isolated = state.isolated;
    const legendButtons = series.map(({ id }, index) => {
      const item = element('li');
      const button = element('button', 'sv-legend-button');
      button.type = 'button';
      button.dataset.state = id;
      button.setAttribute('aria-pressed', String(id === state.isolated));
      button.append(swatch(id, initials[index]), names[index]);
      button.addEventListener('click', () => {
        plot.dataset.isolated = plot.dataset.isolated === id ? '' : id;
        legendButtons.forEach((entry) => entry.setAttribute('aria-pressed', String(entry.dataset.state === plot.dataset.isolated)));
      });
      item.append(button);
      legend.append(item);
      return button;
    });

    plot.append(grid, bars, xAxis);
    scroller.append(plot);
    frame.append(timeAxis, scroller, tip);
    return { frame, legend, plot, scroller, buttons, legendButtons };
  }

  function renderStats(data) {
    if (!data || (data.range_key && data.range_key !== currentRange)) return;
    const locale = currentLang.startsWith('zh') ? 'zh-CN' : 'en';
    const today = currentRange === 'today';
    const totals = series.map(({ id }) => count(data[`total_${id}_seconds`]));
    const metrics = {
      statsActiveValue: formatDuration(total(totals)),
      statsWorkValue: formatDuration(totals[0]),
      statsIdleValue: formatDuration(totals[2]),
      statsReminderValue: new Intl.NumberFormat(locale).format(count(data.total_reminders)),
    };
    for (const [id, value] of Object.entries(metrics)) {
      const node = document.getElementById(id);
      if (node && node.textContent !== value) node.textContent = value;
    }
    rangeButtons.forEach((button) => {
      const active = button.dataset.range === currentRange;
      button.classList.toggle('active', active);
      button.setAttribute('aria-pressed', String(active));
    });

    const rows = buildRows(Array.isArray(data.bars) ? data.bars : [], today, locale);
    const names = series.map(({ label: key }) => label(key));
    const title = label(today ? 'statsChartToday' : 'statsChartDays');
    const signature = JSON.stringify([currentRange, currentLang, title, names, rows]);
    if (previous?.root === statsDays && previous.signature === signature) return;
    const old = previous?.root === statsDays && previous.range === currentRange ? previous : null;
    const focus = document.activeElement;
    const rawBars = Array.isArray(data.bars) ? data.bars : [];

    // The day is a stepped ribbon of dominant states; 7d/20d stay stacked bars.
    if (today && typeof window.renderWave === 'function') {
      const waveSignature = JSON.stringify([currentLang, rawBars]);
      if (previous?.root === statsDays && previous.waveSignature === waveSignature) return;
      const empty = statsDays.querySelector('.sv-empty');
      statsDays.replaceChildren();
      statsDays.classList.remove('sv-root');
      const waves = window.renderWave(statsDays, rawBars);
      if (!waves && !empty) statsDays.append(element('p', 'sv-empty', t('statsNoData')));
      else if (waves) empty?.remove();
      previous = { root: statsDays, range: currentRange, waveSignature, waves };
      return;
    }

    const state = {
      selected: old?.chart?.buttons.find((button) => button.tabIndex === 0)?.dataset.key,
      isolated: old?.chart?.plot.dataset.isolated || '',
    };
    const plotScroll = old?.chart?.scroller.scrollLeft || 0;
    const maximum = rows.reduce((max, row) => Math.max(max, total(row.values)), 0);
    const figure = element('figure', 'sv-figure');
    const caption = element('figcaption', 'sv-caption');
    const heading = element('h3', 'sv-title', title);
    heading.id = 'stats-view-title';
    figure.setAttribute('aria-labelledby', heading.id);
    caption.append(heading);
    figure.append(caption);

    let chart = null;
    let table = null;
    if (maximum > 0) {
      caption.append(element('p', 'sv-axis-title', label('statsChartDuration')));
      chart = buildChart(rows, today, currentRange === '20d', maximum, state, names);
      table = buildTable(rows, heading.id, label(today ? 'statsChartTime' : 'statsChartDate'), names, old?.table?.open || false);
      figure.append(chart.legend, chart.frame, table);
    } else {
      figure.append(element('p', 'sv-empty', label('statsChartNoTime')));
    }

    statsDays.classList.add('sv-root');
    statsDays.replaceChildren(figure);
    previous = { root: statsDays, range: currentRange, signature, chart, table };
    if (chart) chart.scroller.scrollLeft = plotScroll;
    // Minute refreshes keep a keyboard reader on the same chart control.
    if (chart && old?.chart?.buttons.includes(focus)) {
      chart.buttons.find((button) => button.dataset.key === focus.dataset.key)?.focus({ preventScroll: true });
    } else if (chart && old?.chart?.legendButtons.includes(focus)) {
      chart.legendButtons.find((button) => button.dataset.state === focus.dataset.state)?.focus({ preventScroll: true });
    } else if (table && old?.table?.contains(focus)) {
      const selector = focus.tagName === 'SUMMARY' ? 'summary' : '.sv-table-scroll';
      const target = table.querySelector(selector);
      if (selector === '.sv-table-scroll') target.scrollLeft = focus.scrollLeft;
      target.focus({ preventScroll: true });
    }
  }

  window.renderStats = renderStats;
  window.redrawWave = () => previous?.waves?.redraw();
})();
