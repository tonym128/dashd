// The Models table.

import { escapeHtml, formatMoney, dashdRefreshers } from './util.js';
import { dashboardData, refillArray } from './data.js';
import { emptyRow, sortData, setupSorting, updateSortIcons } from './datatable.js';
import { formatFullNumber, formatCompactNumber, formatLatency, tokenTitle, formatRate } from './format.js';
import { filterLink } from './links.js';

// Columns in the table: the Go test holds the template and the cells to this.
const MODELS_COLUMNS = 16;

const models = (dashboardData.models || []).slice();
let modelSort = { field: 'cost', asc: false };

const modelToProvider = {};
function indexProviders() {
    (dashboardData.providers || []).forEach(p => {
        (p.models || []).forEach(m => {
            modelToProvider[m] = p.name;
        });
    });
}
indexProviders();

// Median and 95th percentile of the calls that were measured, or a dash. A model
// nobody proxied has no latency, which is not the same as a latency of zero.
function latencyCell(m, name) {
    const measured = Number(m[name + '_calls']) || 0;
    const title = `measured on ${formatFullNumber(measured)} of ${formatFullNumber(m.messages)} calls`;
    if (!measured) return `<td class="numeric" title="${title}">–</td>`;
    return `<td class="numeric" title="median · 95th percentile, ${title}">${formatLatency(m[name + '_p50'])} <span class="muted">· ${formatLatency(m[name + '_p95'])}</span></td>`;
}

// How many of a model's calls the latency columns speak for. First token has
// its own count when some measured calls were not streamed.
function coverageCell(m) {
    const response = Number(m.response_calls) || 0;
    const first = Number(m.first_token_calls) || 0;
    const streamed = response && first !== response ? ` <span class="muted">(first token ${formatCompactNumber(first)})</span>` : '';
    const title = `response time measured on ${formatFullNumber(response)} and first token on ${formatFullNumber(first)} of ${formatFullNumber(m.messages)} calls`;
    return `<td class="numeric" title="${title}">${formatCompactNumber(response)} of ${formatCompactNumber(m.messages)}${streamed}</td>`;
}

function renderModels() {
    const tbody = document.getElementById('models-tbody');
    if (!tbody) return;
    const sorted = sortData(models, modelSort);
    if (!sorted.length) {
        tbody.innerHTML = emptyRow(MODELS_COLUMNS, 'No model calls in this view.');
        return;
    }

    tbody.innerHTML = sorted.map(m => {
        const prov = modelToProvider[m.name] || 'Other';
        const provClass = 'provider-' + prov.toLowerCase().replace(/[^a-z0-9]/g, '');
        const modelClass = m.name.toLowerCase().includes('claude') ? 'model-claude' : 'model-other';
        // The tooltip lists every token column the row carries, which is what
        // the breakdown columns exist for: a total alone says nothing about
        // whether a cheap run was mostly cached.
        const breakdown = tokenTitle(m);

        return `
            <tr>
                <td><a href="${filterLink('model', m.name)}" class="model-tag ${modelClass} ${escapeHtml(provClass)}" title="Filter to ${escapeHtml(m.name)} · provider: ${escapeHtml(prov)}">${escapeHtml(m.name)}</a></td>
                <td class="numeric" title="${formatFullNumber(m.messages)}">${formatCompactNumber(m.messages)}</td>
                <td class="tokens numeric" title="${escapeHtml(breakdown)}">${formatCompactNumber(m.tokens)}</td>
                <td class="tokens numeric" title="${formatFullNumber(m.input_tokens)}">${formatCompactNumber(m.input_tokens)}</td>
                <td class="tokens numeric" title="${formatFullNumber(m.output_tokens)}">${formatCompactNumber(m.output_tokens)}</td>
                <td class="tokens numeric" title="${formatFullNumber(m.cache_read_tokens)}">${formatCompactNumber(m.cache_read_tokens)}</td>
                <td class="tokens numeric" title="${formatFullNumber(m.cache_write_tokens)}">${formatCompactNumber(m.cache_write_tokens)}</td>
                <td class="tokens numeric" title="${formatFullNumber(m.reasoning_tokens)}">${formatCompactNumber(m.reasoning_tokens)}</td>
                <td class="c-blue numeric">${formatRate(m.avg_tps)}</td>
                <td class="cost numeric">${formatMoney(m.cost)}</td>
                <td class="numeric" title="average cost per call">${formatMoney(Number(m.per_call || 0), 4)}</td>
                <td class="numeric" title="cost per 1,000 generated (output + reasoning) tokens">${formatMoney(Number(m.per_1k_output || 0), 4)}</td>
                <td class="numeric">
                    <div class="bar-container bar-inline">
                        <div class="bar" data-w="${m.pct}%"></div>
                    </div>
                    ${m.pct.toFixed(1)}%
                </td>
                ${latencyCell(m, 'first_token')}
                ${latencyCell(m, 'response')}
                ${coverageCell(m)}
            </tr>
        `;
    }).join('');
}

export function setupModels() {
    setupSorting('models-table', modelSort, renderModels);
    dashdRefreshers.push(() => {
        refillArray(models, dashboardData.models);
        indexProviders();
        renderModels();
    });
    renderModels();
    updateSortIcons('models-table', modelSort);
}
