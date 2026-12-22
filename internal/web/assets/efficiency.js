// Efficiency cards: cache hit rate, cost per output token, cache savings.

import { escapeHtml, formatMoney, dashdRefreshers } from './util.js';
import { dashboardData } from './data.js';
import { formatCompactNumber } from './format.js';

function renderEfficiency() {
    const grid = document.getElementById('efficiency-grid');
    if (!grid) return;
    const e = dashboardData.efficiency || {};
    const card = (label, value, note) => `
        <div class="stat-card"><div class="label">${escapeHtml(label)}</div>
        <div class="value">${escapeHtml(value)}</div>${note ? `<div class="stat-note">${escapeHtml(note)}</div>` : ''}</div>`;
    grid.innerHTML = [
        card('Cache hit rate', `${(Number(e.cache_hit_pct) || 0).toFixed(1)}%`, 'prompt tokens read from cache'),
        card('Cache savings', formatMoney(Number(e.cache_savings_usd) || 0), `${formatMoney(Number(e.cost_without_cache_usd) || 0)} uncached`),
        card('Cost per 1K output', formatMoney(Number(e.cost_per_1k_output) || 0, 4), 'reasoning included'),
        card('Cost per call', formatMoney(Number(e.cost_per_call) || 0, 4), ''),
        card('Avg context', formatCompactNumber(Math.round(Number(e.avg_context_tokens) || 0)), 'prompt tokens per call'),
    ].join('');
}

export function setupEfficiency() {
    dashdRefreshers.push(renderEfficiency);
    renderEfficiency();
}
