// Activity & throughput: messages sent, tokens produced, and how quickly
// responses came back, over a rolling window that ends at the newest call.
//
// The series is fetched from /api/activity rather than read out of the page
// payload. That is what lets any window be exact: the server buckets the stored
// calls over the range asked for, so a chart of last March is as accurate as a
// chart of this afternoon even though March's logs are long gone.

import { escapeHtml, formatMoney, dashdRefreshers } from './util.js';
import { emptyRow } from './datatable.js';
import { formatFullNumber, formatCompactNumber, formatDuration, trimOneDecimal } from './format.js';

// Columns in the table: the Go test holds the template and the cells to this.
const ACTIVITY_COLUMNS = 9;

export function setupActivity() {
    const chartEl = document.getElementById('activity-chart');
    if (!chartEl) return; // Section not rendered

    const summaryEl = document.getElementById('activity-summary');
    const badgeEl = document.getElementById('activity-window-badge');
    const tbodyEl = document.getElementById('activity-tbody');
    const rangeEl = document.getElementById('activity-range');
    const metricEl = document.getElementById('activity-metric');
    const stepEl = document.getElementById('activity-step');
    const noteEl = document.querySelector('.activity-note');

    const DAY = 86400e3;
    const HOUR = 3600e3;

    // Every metric is derived from the same summed bucket fields, so switching
    // metric never changes what the window totals report.
    const METRICS = {
        messages: {
            label: 'Messages',
            color: '#58a6ff',
            value: b => b.messages,
            format: v => formatFullNumber(v),
        },
        outputTokens: {
            label: 'Output tokens',
            color: '#3fb950',
            value: b => b.output_tokens,
            format: v => formatCompactNumber(v),
        },
        totalTokens: {
            label: 'Total tokens',
            color: '#a371f7',
            value: b => b.total_tokens,
            format: v => formatCompactNumber(v),
        },
        throughput: {
            label: 'Throughput',
            color: '#3fb950',
            // Output over the time actually spent waiting on responses.
            // Weighting by seconds is the same rule the rest of the dashboard
            // uses for tokens/s, so the chart and the global card agree.
            value: b => (b.llm_seconds > 0 ? b.output_tokens / b.llm_seconds : 0),
            format: v => trimOneDecimal(v) + ' tok/s',
        },
        latency: {
            label: 'Response time',
            color: '#d29922',
            value: b => (b.messages > 0 ? b.llm_seconds / b.messages : 0),
            format: v => (v > 0 ? formatDuration(v) : '—'),
        },
        cost: {
            label: 'Cost',
            color: '#3fb950',
            value: b => b.cost,
            format: v => formatMoney(v),
        },
    };

    // The controls live in the query string, like the filter bar, so a reload or
    // a shared link keeps the view.
    function readControlState() {
        const params = new URLSearchParams(window.location.search);
        const apply = (el, value, fallback) => {
            if (!el || value === null) return;
            const valid = Array.from(el.options).some(o => o.value === value);
            el.value = valid ? value : fallback;
        };
        apply(rangeEl, params.get('aw'), '86400');
        apply(metricEl, params.get('am'), 'messages');
        apply(stepEl, params.get('as'), 'auto');
    }

    function writeControlState() {
        if (!window.history || !window.history.replaceState) return;
        const params = new URLSearchParams(window.location.search);
        const put = (key, el, fallback) => {
            const value = el ? el.value : '';
            if (!value || value === fallback) params.delete(key);
            else params.set(key, value);
        };
        put('aw', rangeEl, '86400');
        put('am', metricEl, 'messages');
        put('as', stepEl, 'auto');
        const query = params.toString();
        window.history.replaceState(
            null, '', window.location.pathname + (query ? '?' + query : '')
        );
    }

    function currentMetric() {
        return METRICS[metricEl && metricEl.value] || METRICS.messages;
    }

    // ---------------------------------------------------------------- fetch

    let requestToken = 0;

    async function load() {
        const token = ++requestToken;
        const params = new URLSearchParams(window.location.search);
        // Only the axes that change this series are sent; the rest are already in
        // the query string the filter bar maintains.
        ['model', 'agent', 'project', 'date_from', 'date_to'].forEach(k => {
            const v = params.get(k);
            if (v) params.set(k, v);
        });
        params.set('range', rangeEl ? rangeEl.value : '86400');
        if (stepEl && stepEl.value && stepEl.value !== 'auto') {
            params.set('step', stepEl.value);
        } else {
            params.delete('step');
        }

        if (badgeEl) badgeEl.textContent = 'loading…';
        try {
            const resp = await fetch('/api/activity?' + params.toString(), {
                headers: { 'Accept': 'application/json' },
            });
            if (!resp.ok) throw new Error('status ' + resp.status);
            const data = await resp.json();
            // A slower earlier request must not overwrite a newer one.
            if (token !== requestToken) return;
            render(data);
        } catch (err) {
            if (token !== requestToken) return;
            if (chartEl) {
                chartEl.innerHTML =
                    '<div class="activity-empty">Could not load activity: ' +
                    escapeHtml(String(err)) + '</div>';
            }
            if (badgeEl) badgeEl.textContent = 'unavailable';
            if (typeof window !== 'undefined' && typeof window.showDashdToast === 'function') {
                window.showDashdToast('Could not load activity');
            }
        }
    }

    // ---------------------------------------------------------------- render

    function render(data) {
        const buckets = data.buckets || [];
        const step = data.step * 1000;
        const metric = currentMetric();

        if (noteEl) {
            noteEl.style.display = data.oldest ? 'none' : 'block';
        }

        if (!buckets.length) {
            if (badgeEl) badgeEl.textContent = 'no activity';
            if (summaryEl) summaryEl.innerHTML = '';
            if (chartEl) {
                chartEl.innerHTML =
                    '<div class="activity-empty">No calls in this window.</div>';
            }
            if (tbodyEl) {
                tbodyEl.innerHTML = emptyRow(ACTIVITY_COLUMNS, 'No calls in this window.');
            }
            return;
        }

        const active = buckets.filter(b => b.messages > 0).length;
        if (badgeEl) {
            badgeEl.textContent = buckets.length + ' × ' + stepLabel(data.step) +
                ' · ' + active + ' active';
        }
        if (summaryEl) summaryEl.innerHTML = summarize(buckets, metric, data.step);
        chartEl.innerHTML = chart(buckets, metric, step, data);
        if (tbodyEl) tbodyEl.innerHTML = renderActivityTable(buckets, step, data);
    }

    function summarize(buckets, metric, stepSeconds) {
        const total = emptyBucket();
        buckets.forEach(b => {
            total.messages += b.messages;
            total.input_tokens += b.input_tokens;
            total.output_tokens += b.output_tokens;
            total.cache_read_tokens += b.cache_read_tokens;
            total.cache_write_tokens += b.cache_write_tokens;
            total.reasoning_tokens += b.reasoning_tokens;
            total.total_tokens += b.total_tokens;
            total.llm_seconds += b.llm_seconds;
            total.cost += b.cost;
            total.unpriced += b.unpriced || 0;
        });
        const values = buckets.map(metric.value);
        const peak = values.length ? Math.max(...values) : 0;
        const active = buckets.filter(b => b.messages > 0).length;

        const cards = [
            ['Messages sent', formatFullNumber(total.messages)],
            ['Output tokens', formatCompactNumber(total.output_tokens)],
            ['Total tokens', formatCompactNumber(total.total_tokens)],
            ['Throughput',
                total.llm_seconds > 0
                    ? trimOneDecimal(total.output_tokens / total.llm_seconds) + ' tok/s'
                    : '—'],
            ['Avg response',
                total.messages > 0 ? formatDuration(total.llm_seconds / total.messages) : '—'],
            ['Cost', formatMoney(total.cost)],
            ['Peak ' + metric.label.toLowerCase(), peak > 0 ? metric.format(peak) : '—'],
            ['Active time',
                active > 0 ? formatDuration(active * stepSeconds) : '—'],
        ];
        // A model with no known price contributes tokens but no cost. Saying so
        // keeps a $0.00 from reading as "free".
        if (total.unpriced > 0) {
            cards.push(['Unpriced calls', formatFullNumber(total.unpriced)]);
        }

        return cards.map(([label, value]) =>
            '<div class="activity-summary-item">' +
            '<div class="label">' + escapeHtml(label) + '</div>' +
            '<div class="value">' + escapeHtml(value) + '</div></div>'
        ).join('');
    }

    function chart(buckets, metric, step, data) {
        // The server sends only non-empty buckets; gaps are filled here so an
        // idle stretch reads as idle rather than as missing data.
        // The server sends `t` in seconds; the axis works in milliseconds.
        // Normalising on the way in means a real bucket and a synthesised gap
        // are the same shape, rather than real buckets being labelled as 1970.
        // The server decides where every bucket boundary is; the browser only
        // fills the gaps between the buckets it was given.
        //
        // Re-deriving boundaries here was wrong: the server buckets on epoch
        // arithmetic, while flooring to a local midnight drifts by an hour across
        // a DST change. On such a day nothing matched, the chart came back empty,
        // and the table beneath it was full.
        const byStart = new Map();
        buckets.forEach(b => {
            const normalised = Object.assign({}, b, { t: b.t * 1000 });
            byStart.set(normalised.t, normalised);
        });
        const filled = [];
        if (byStart.size) {
            const first = byStart.keys().next().value;
            const last = Array.from(byStart.keys()).pop();
            for (let t = first; t <= last; t += step) {
                filled.push(byStart.get(t) || Object.assign(emptyBucket(), { t }));
            }
        }
        if (!filled.length) return '<div class="activity-empty">No activity.</div>';

        const values = filled.map(metric.value);
        const max = Math.max(...values, 0);
        // The newest bucket is the one the server is still filling.
        const current = filled[filled.length - 1].t;

        const columns = filled.map(bucket => {
            const value = metric.value(bucket);
            const height = max > 0 && value > 0 ? Math.max((value / max) * 100, 0.6) : 0;
            const classes = ['activity-col'];
            if (value <= 0) classes.push('empty');
            // The newest bucket is only partly elapsed, so it is marked rather
            // than silently shown as a full-width total.
            if (bucket.t === current) classes.push('partial');
            const lines = [bucketLabel(bucket.t, step)];
            if (bucket.t === current) lines.push('partial window, still filling');
            if (value > 0) {
                lines.push(metric.label + ': ' + metric.format(value));
                if (metric !== METRICS.messages) {
                    lines.push('Messages: ' + formatFullNumber(bucket.messages));
                }
                const tput = bucket.llm_seconds > 0
                    ? bucket.output_tokens / bucket.llm_seconds : 0;
                const resp = bucket.messages > 0
                    ? bucket.llm_seconds / bucket.messages : 0;
                lines.push('Output: ' + formatFullNumber(bucket.output_tokens));
                lines.push('Input: ' + formatFullNumber(bucket.input_tokens));
                lines.push('Throughput: ' +
                    (tput ? trimOneDecimal(tput) + ' tok/s' : '—'));
                lines.push('Avg response: ' + (resp ? formatDuration(resp) : '—'));
                lines.push('Cost: ' + formatMoney(bucket.cost, 4));
            } else {
                lines.push('No calls');
            }
            const color = value > 0 ? metric.color : '';
            return '<div class="' + classes.join(' ') + '" title="' +
                escapeHtml(lines.join('\n')) + '">' +
                '<div class="activity-col-fill" data-h="' + height.toFixed(2) + '%"' +
                (color ? ' data-bg="' + escapeHtml(color) + '"' : '') + '></div></div>';
        }).join('');

        // Label roughly a dozen buckets, however many there are.
        const every = Math.max(1, Math.ceil(filled.length / 12));
        const axis = filled.map((bucket, i) => {
            const show = i % every === 0 || i === filled.length - 1;
            return '<span class="activity-axis-tick">' +
                (show ? escapeHtml(axisLabel(bucket.t, step, data.from * 1000, data.to * 1000)) : '') + '</span>';
        }).join('');

        // An all-zero window has no meaningful top of scale, and inventing one
        // would put a number on the axis that is not in the data.
        const ticks = max > 0
            ? [1, 0.5, 0].map(f => {
                const bottom = f * 100;
                const label = f === 0 ? '0' : metric.format(max * f);
                return '<span class="activity-y-tick" data-bottom="' + bottom + '%">' +
                    escapeHtml(label) + '</span>';
            }).join('')
            : '<span class="activity-y-tick" data-bottom="0%">0</span>';
        const gridlines = max > 0
            ? [50, 0].map(f =>
                '<div class="activity-gridline" data-bottom="' + f + '%"></div>').join('')
            : '';

        return '<div class="activity-plot">' +
            '<div class="activity-yaxis">' + ticks + '</div>' +
            '<div class="activity-plotarea">' + gridlines +
            '<div class="activity-columns">' + columns + '</div></div></div>' +
            '<div class="activity-axis">' + axis + '</div>';
    }

    function renderActivityTable(buckets, step, data) {
        const current = buckets.length
            ? buckets[buckets.length - 1].t * 1000
            : 0;
        const rows = [...buckets].reverse().map(bucket => {
            // Seconds to milliseconds, matching what the chart shows.
            bucket = Object.assign({}, bucket, { t: bucket.t * 1000 });
            const tput = bucket.llm_seconds > 0
                ? bucket.output_tokens / bucket.llm_seconds : 0;
            const resp = bucket.messages > 0
                ? bucket.llm_seconds / bucket.messages : 0;
            const partial = bucket.t === current;
            return '<tr>' +
                '<td class="bucket-label' + (partial ? ' current' : '') + '" data-sort-value="' + bucket.t + '">' +
                    escapeHtml(bucketLabel(bucket.t, step)) +
                    (partial ? ' (partial)' : '') + '</td>' +
                '<td class="numeric">' + formatFullNumber(bucket.messages) + '</td>' +
                '<td class="numeric">' + formatFullNumber(bucket.output_tokens) + '</td>' +
                '<td class="numeric">' + formatFullNumber(bucket.input_tokens) + '</td>' +
                '<td class="numeric" title="' +
                    escapeHtml(formatFullNumber(bucket.total_tokens)) + '">' +
                    formatCompactNumber(bucket.total_tokens) + '</td>' +
                '<td class="numeric">' + (tput ? trimOneDecimal(tput) : '—') + '</td>' +
                '<td class="numeric">' + (resp ? formatDuration(resp) : '—') + '</td>' +
                '<td class="numeric">' + formatDuration(bucket.llm_seconds) + '</td>' +
                '<td class="numeric">' + escapeHtml(formatMoney(bucket.cost, 4)) + '</td></tr>';
        }).join('');
        return rows || emptyRow(ACTIVITY_COLUMNS, 'No activity in this window.');
    }

    // ---------------------------------------------------------------- helpers

    function emptyBucket() {
        return {
            t: 0, messages: 0, input_tokens: 0, output_tokens: 0,
            cache_read_tokens: 0, cache_write_tokens: 0, reasoning_tokens: 0,
            total_tokens: 0, llm_seconds: 0, cost: 0, unpriced: 0,
        };
    }

    function stepLabel(seconds) {
        if (seconds >= 86400) return trimOneDecimal(seconds / 86400) + 'd';
        if (seconds >= 3600) return trimOneDecimal(seconds / 3600) + 'h';
        if (seconds >= 60) return trimOneDecimal(seconds / 60) + 'm';
        return seconds + 's';
    }

    function axisLabel(ms, step, from, to) {
        const d = new Date(ms);
        if (step >= DAY) {
            return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
        }
        // An hourly tick is labelled with the day as well as the hour once the
        // window spans one. Without it a 24-hour view whose labels are all "03"
        // reads as a rendering fault rather than as the clock going round.
        const spansDays = to - from > 20 * HOUR;
        if (step >= HOUR && spansDays) {
            return d.toLocaleDateString(undefined, { weekday: 'short' }) + ' ' +
                d.toLocaleTimeString(undefined, { hour: '2-digit' });
        }
        return d.toLocaleTimeString(undefined, {
            hour: '2-digit', minute: step < HOUR ? '2-digit' : undefined,
        });
    }

    function bucketLabel(ms, step) {
        const start = new Date(ms);
        if (step >= DAY) {
            return start.toLocaleDateString(undefined, {
                weekday: 'short', month: 'short', day: 'numeric',
            });
        }
        const end = new Date(ms + step);
        const time = t => t.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
        return time(start) + ' – ' + time(end);
    }

    // ---------------------------------------------------------------- wiring

    [rangeEl, metricEl, stepEl].forEach(el => {
        if (el) {
            el.addEventListener('change', () => {
                writeControlState();
                load();
            });
        }
    });

    readControlState();
    load();
    dashdRefreshers.push(load);
}
