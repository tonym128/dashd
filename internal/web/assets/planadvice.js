// The Planning view's plan advisor: recent whole months at pay-per-token
// prices against the subscription and the provider's other plans.
//
// The server words every verdict and reason; this only lays them out, so the
// page, the API and `dashd plans` never disagree about what is known.

import { escapeHtml, formatMoney, dashdRefreshers } from './util.js';
import { formatCompactNumber } from './format.js';
import { currentFilterParams } from './links.js';

const PLAN_FITS = {
    fits: ['c-green', 'Probably'],
    exceeds: ['c-red', 'No'],
    unknown: ['c-yellow', 'Unknown'],
    current: ['', 'As recorded'],
    no_limit: ['', 'No limit'],
};
let planAdviceRequest = 0;

export async function loadPlanAdvice() {
    const body = document.getElementById('plan-advice-body');
    if (!body) return;
    const params = currentFilterParams();
    ['range', 'date_from', 'date_to'].forEach(k => params.delete(k));
    const months = document.getElementById('plan-advice-months');
    params.set('months', (months && months.value) || '3');
    // A slow answer to an earlier choice must not replace a later one.
    const request = ++planAdviceRequest;
    let html;
    try {
        const resp = await fetch('/api/plan-advice?' + params.toString(), { headers: { 'Accept': 'application/json' } });
        if (!resp.ok) throw new Error((await resp.text()).trim() || ('status ' + resp.status));
        html = planAdviceHtml(await resp.json());
    } catch (err) {
        html = `<p class="section-note">Could not compare plans: ${escapeHtml(err && err.message || err)}</p>`;
    }
    if (request !== planAdviceRequest) return;
    body.innerHTML = html;
    if (document.dispatchEvent) document.dispatchEvent(new Event('dashd:tables')); // tables.js makes them sortable
}

function planPriceSource(o) {
    if (o.id === 'pay-per-token') return 'list prices';
    const label = o.price_from === 'table' ? 'price page' : o.price_from;
    // Only a web address becomes a link: the source can come from a user's file.
    const link = /^https?:\/\//.test(o.source || '')
        ? `<a href="${escapeHtml(o.source)}" target="_blank" rel="noopener noreferrer">${escapeHtml(label)}</a>` : escapeHtml(label);
    return link + (o.checked ? `, checked ${escapeHtml(o.checked)}` : '');
}

function planOptionRow(o, s) {
    const [cls, fit] = PLAN_FITS[o.fit] || ['', o.fit];
    const compared = s.complete_months > 0;
    const pay = o.id === 'pay-per-token';
    const floor = pay && s.unpriced_calls > 0 ? 'at least ' : '';
    return `<tr>
        <td data-sort-value="${escapeHtml(o.name)}">${escapeHtml(o.name)}${o.current ? ' <span class="badge">yours</span>' : ''}${o.id === s.verdict.cheapest ? ' <span class="badge">cheapest known</span>' : ''}${o.note ? `<div class="source-detail">${escapeHtml(o.note)}</div>` : ''}</td>
        <td class="numeric" data-sort-value="${pay && !compared ? '' : Number(o.monthly_usd)}">${pay && !compared ? '–' : floor + formatMoney(o.monthly_usd)}</td>
        <td class="numeric" data-sort-value="${compared ? Number(o.total_usd) : ''}">${compared ? floor + formatMoney(o.total_usd) : '–'}</td>
        <td data-sort-value="${escapeHtml(fit)}"><span class="${cls}">${escapeHtml(fit)}</span><div class="source-detail">${escapeHtml(o.fit_reason)}</div></td>
        <td>${planPriceSource(o)}</td>
    </tr>`;
}

function planMonthText(m) {
    const bits = [`${escapeHtml(m.month)}: ${formatMoney(m.cost_usd)}`];
    if (m.unpriced_calls) bits.push(`${formatCompactNumber(m.unpriced_calls)} calls unpriced`);
    if (m.partial) bits.push(`${escapeHtml(m.partial)}, not compared`);
    return bits.join(', ');
}

function planAdviceHtml(doc) {
    const subs = doc.subscriptions || [];
    if (!subs.length) return '<div class="empty-state"><strong>No usage in these months.</strong></div>';
    const list = items => items.length ? `<ul class="plan-advice-notes">${items.map(n => `<li>${escapeHtml(n)}</li>`).join('')}</ul>` : '';
    const cards = subs.map((s, i) => `
    <div class="plan-advice">
        <h3>${escapeHtml(s.name)} <span class="source-detail">${escapeHtml((s.agents || []).join(', '))}</span></h3>
        <p class="plan-verdict">${escapeHtml(s.verdict.headline)}</p>
        <p>${escapeHtml(s.verdict.detail)}</p>
        <p class="source-detail">Per token, by month. ${(s.months || []).map(planMonthText).join(' · ')}</p>
        ${s.options.length > 1 ? `<table id="plan-advice-table-${i}">
            <thead><tr><th>Option</th><th class="numeric">Per month</th><th class="numeric">Total</th><th>Would it have fitted?</th><th>Price from</th></tr></thead>
            <tbody>${s.options.map(o => planOptionRow(o, s)).join('')}</tbody>
        </table>` : ''}
        ${list(s.notes || [])}
    </div>`);
    const undated = doc.undated_calls ? [`${formatCompactNumber(doc.undated_calls)} calls with no timestamp are left out.`] : [];
    return cards.join('') + list(undated.concat(doc.notes || []));
}

export function setupPlanAdvice() {
    const months = document.getElementById('plan-advice-months');
    if (months && months.addEventListener) months.addEventListener('change', loadPlanAdvice);
    const form = document.getElementById('plan-advice-form');
    if (form && form.addEventListener) form.addEventListener('submit', e => e.preventDefault());
    dashdRefreshers.push(() => {
        const section = document.getElementById('plan-advice-section');
        if (section && section.classList && !section.classList.contains('is-hidden')) loadPlanAdvice();
    });
}
