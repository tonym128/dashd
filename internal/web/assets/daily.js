// The daily spending chart, with its weekly and monthly rollups.

import { escapeHtml, formatMoney, dashdRefreshers } from './util.js';
import { dashboardData } from './data.js';
import { filterLink, dayLink } from './links.js';

export function setupDailySpending() {
    let dailyStats = [];
    let allModels = [];
    function readDaily() {
        dailyStats = dashboardData.dailyStats || [];
        // Collect all model names ordered by total cost (highest first)
        const modelTotals = {};
        dailyStats.forEach(d => {
            Object.entries(d.models).forEach(([m, c]) => {
                modelTotals[m] = (modelTotals[m] || 0) + c;
            });
        });
        allModels = Object.keys(modelTotals).sort(
            (a, b) => modelTotals[b] - modelTotals[a]
        );
    }
    readDaily();
    dashdRefreshers.push(() => { readDaily(); render(); });

    // Distinct colour palette — one colour per model.
    // We cycle through a fixed set so the same model always
    // gets the same colour across page reloads.
    const PALETTE = [
        '#3fb950', // green  (matches accent-green)
        '#58a6ff', // blue
        '#a371f7', // purple
        '#d29922', // yellow
        '#f85149', // red
        '#39d353', // bright green
        '#79c0ff', // light blue
        '#ff7b72', // salmon
        '#ffa657', // orange
        '#56d364', // lime
        '#bc8cff', // lavender
        '#e3b341', // amber
    ];
    function modelColor(model, idx) {
        return PALETTE[idx % PALETTE.length];
    }

    // Only show the last 14 days by default; full history is
    // accessible via a toggle.
    const RECENT_DAYS = 14;
    let showAll = false;
    let rollupMode = 'daily';

    function aggregateSpending(days, mode) {
        if (mode === 'daily') return days;
        const buckets = {};
        const order = [];
        days.forEach(d => {
            let key = d.day.slice(0, 7); // monthly: YYYY-MM
            if (mode === 'weekly') {
                const dt = new Date(d.day + 'T00:00:00');
                const day = dt.getDay();
                const diff = dt.getDate() - day + (day === 0 ? -6 : 1);
                dt.setDate(diff);
                const y = dt.getFullYear();
                const m = String(dt.getMonth() + 1).padStart(2, '0');
                const dd = String(dt.getDate()).padStart(2, '0');
                key = `Wk ${y}-${m}-${dd}`;
            }
            if (!buckets[key]) {
                buckets[key] = { day: key, cost: 0, models: {} };
                order.push(key);
            }
            buckets[key].cost += d.cost;
            Object.entries(d.models || {}).forEach(([m, c]) => {
                buckets[key].models[m] = (buckets[key].models[m] || 0) + c;
            });
        });
        return order.map(k => buckets[k]);
    }

    function getVisibleDays() {
        const series = aggregateSpending(dailyStats, rollupMode);
        return showAll ? series : series.slice(-RECENT_DAYS);
    }

    const rollupTabs = document.getElementById('daily-rollup-tabs');
    if (rollupTabs && rollupTabs.addEventListener) {
        rollupTabs.addEventListener('click', event => {
            const btn = event.target.closest('[data-daily-rollup]');
            if (!btn) return;
            rollupMode = btn.dataset.dailyRollup || 'daily';
            rollupTabs.querySelectorAll('[data-daily-rollup]').forEach(t => {
                const active = t.dataset.dailyRollup === rollupMode;
                t.classList.toggle('is-active', active);
                t.setAttribute('aria-selected', active ? 'true' : 'false');
            });
            render();
        });
    }

    function render() {
        const container = document.getElementById('daily-chart-content');
        const visible = getVisibleDays();
        if (!visible.length) {
            // Blank space is not a message. The chart is the biggest thing on
            // the page, so on a fresh install it is the first thing looked at.
            if (container) {
                container.innerHTML =
                    '<div class="empty-state">' +
                    '<strong>No spending recorded yet.</strong>' +
                    '<span>It appears once the scanner has read a session log. ' +
                    'The sources panel below reports what was looked for.</span>' +
                    '</div>';
            }
            return;
        }

        const maxCost = Math.max(...visible.map(d => d.cost), 0.0001);

        // Group days by YYYY-MM for monthly totals
        const monthTotals = {};
        // Over every day in the view, not just the ones shown: a month row that
        // sums two weeks reads as the month.
        (rollupMode === 'daily' ? dailyStats : visible).forEach(d => {
            const month = d.day.slice(0, 7);
            if (!monthTotals[month]) {
                monthTotals[month] = {cost: 0, models: {}};
            }
            monthTotals[month].cost += d.cost;
            Object.entries(d.models).forEach(([m, c]) => {
                monthTotals[month].models[m] =
                    (monthTotals[month].models[m] || 0) + c;
            });
        });

        let html = '';

        // Legend
        if (allModels.length > 0) {
            html += '<div class="daily-legend">';
            allModels.forEach((m, i) => {
                const color = modelColor(m, i);
                const shortName = m.length > 35
                    ? m.slice(0, 32) + '...' : m;
                html += `<span class="legend-item">
                    <span class="legend-dot" data-bg="${color}"></span>
                    ${escapeHtml(shortName)}
                </span>`;
            });
            html += '</div>';
        }

        let prevMonth = null;

        visible.forEach(d => {
            const month = d.day.slice(0, 7);

            // Insert monthly total separator when month changes
            // (after we have seen all days of the previous month)
            if (rollupMode === 'daily' && prevMonth && month !== prevMonth) {
                html += renderMonthRow(prevMonth, monthTotals[prevMonth]);
            }
            prevMonth = month;

            // Stacked bar for this day
            let stackedSegments = '';
            allModels.forEach((m, i) => {
                const mCost = d.models[m] || 0;
                const mPct = (mCost / maxCost * 100);
                if (mPct < 0.01) return;
                stackedSegments += `<a class="bar-segment" href="${filterLink('model', m)}" data-w="${mPct.toFixed(2)}%" data-bg="${modelColor(m, i)}" title="${escapeHtml(m)}: ${formatMoney(mCost, 4)}"></a>`;
            });

            html += `
                <div class="daily-bar">
                    <span class="date">${rollupMode === 'daily' ? `<a href="${dayLink(d.day)}" title="Show only this day">${escapeHtml(d.day)}</a>` : escapeHtml(d.day)}</span>
                    <div class="bar-wrapper">
                        <div class="bar-container stacked">
                            ${stackedSegments}
                        </div>
                    </div>
                    <span class="amount">${formatMoney(d.cost)}</span>
                </div>`;
        });

        // Monthly total for the last visible month
        if (rollupMode === 'daily' && prevMonth) {
            html += renderMonthRow(prevMonth, monthTotals[prevMonth]);
        }

        // Toggle button
        const totalDays = aggregateSpending(dailyStats, rollupMode).length;
        if (totalDays > RECENT_DAYS) {
            const label = showAll
                ? `Show last ${RECENT_DAYS}`
                : `Show all ${totalDays} ${{ weekly: 'weeks', monthly: 'months' }[rollupMode] || 'days'}`;
            html += `<div class="daily-toggle-row">
                <button data-toggle-daily-chart class="copy-btn">${label}</button>
            </div>`;
        }

        document.getElementById('daily-chart-content').innerHTML = html;
    }

    function renderMonthRow(month, mt) {
        const [year, mon] = month.split('-');
        const monthNames = [
            'January', 'February', 'March', 'April', 'May', 'June',
            'July', 'August', 'September', 'October', 'November', 'December'
        ];
        const label = `${monthNames[Number(mon) - 1] || mon} ${year}`;
        let segments = '';
        allModels.forEach((m, i) => {
            const mCost = mt.models[m] || 0;
            const mPct = mt.cost > 0 ? (mCost / mt.cost * 100) : 0;
            if (mPct < 0.01) return;
            segments += `<div class="bar-segment" data-w="${mPct.toFixed(2)}%" data-bg="${modelColor(m, i)}" data-opacity="0.55" title="${escapeHtml(m)}: ${formatMoney(mCost, 4)}"></div>`;
        });
        return `
            <div class="monthly-total-row">
                <span class="date monthly-label">${label}</span>
                <div class="bar-wrapper">
                    <div class="bar-container stacked">
                        ${segments}
                    </div>
                </div>
                <span class="amount monthly-amount">${formatMoney(mt.cost)}</span>
            </div>`;
    }

    document.getElementById('daily-chart-content')?.addEventListener('click', event => {
        if (!event.target.closest('[data-toggle-daily-chart]')) return;
        showAll = !showAll;
        render();
    });

    render();
}
