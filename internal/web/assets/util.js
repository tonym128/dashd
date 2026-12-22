// Helpers shared by the dashboard's modules, and the one place inline
// styles are applied.
//
// This file must not touch the page at load beyond installing the style
// observer: tables.js imports it on the session page too, where none of the
// dashboard's elements exist.

// Escapes a value for HTML, in a text node and in a quoted attribute alike.
//
// This used to round-trip through a detached element's innerHTML, which escapes
// & < > and nothing else. Every value that reaches a title= or a data- attribute
// is attacker-influenced — project paths, model names and session titles are all
// read out of agent logs — so leaving " and ' intact let a crafted log close the
// attribute and add its own. A project path of
//
//     /tmp/evil" onmouseover="window.__xss1=1
//
// rendered as `<td class="project-name" title="/tmp/evil" onmouseover="…">`: a
// live event handler, not an escaped string. There is no element injection to
// worry about, since < > are escaped, but a handler is enough — and this page is
// built around hover tooltips, so onmouseover fires on ordinary use.
//
// Both quotes are escaped, plus the backtick, so a value is also inert if it is
// ever interpolated into a JS string or a template literal.
const HTML_ESCAPES = {
    '&': '&amp;',
    '<': '&lt;',
    '>': '&gt;',
    '"': '&quot;',
    "'": '&#39;',
    '`': '&#96;',
};

export function escapeHtml(text) {
    return String(text == null ? '' : text).replace(/[&<>"'`]/g, ch => HTML_ESCAPES[ch]);
}

// What amounts are shown in. The server puts it on <html>, except for US
// dollars. Every figure the page is given is in US dollars.
const shownIn = (typeof document !== 'undefined' && document.documentElement && document.documentElement.dataset) || {};
export const currency = {
    symbol: shownIn.currency || '$',
    rate: Number(shownIn.currencyRate) || 1,
    noCents: shownIn.currencyCents === 'none',
};

// Money with thousands separators, the one format used across the page.
export function formatMoney(value, digits = 2) {
    const n = (Number(value) || 0) * currency.rate;
    if (currency.noCents) digits = Math.max(0, digits - 2);
    return (n < 0 ? '-' : '') + currency.symbol + Math.abs(n).toLocaleString('en-US', {
        minimumFractionDigits: digits, maximumFractionDigits: digits,
    });
}

// Filtering swaps the data under a live page: app.js replaces the contents of
// dashboardData and then calls every refresher registered here. The argument is
// true for a refresh under the same filter that the reader did not ask for, which
// must leave their place (the page of a table, an answer) as it was.
export const dashdRefreshers = [];

// ── Inline styles without style="" ──────────────────────────────────────
//
// The CSP has no 'unsafe-inline' in style-src, so a style="" attribute in
// markup is ignored. Renderers that need a computed width, height, offset,
// colour or opacity (bar charts, the activity chart) write it as a data-
// attribute instead, and this applies it through the CSSOM, which the CSP
// allows:
//
//     <div class="bar" data-w="42%" data-bg="#5b8def"></div>
//
// A MutationObserver applies them as soon as a renderer's innerHTML lands, so
// no renderer has to remember a second step. Values are set as individual
// properties, never as cssText, so a value can only ever be that one property.
const STYLE_ATTRS = {
    'data-w': 'width',
    'data-h': 'height',
    'data-bottom': 'bottom',
    'data-bg': 'background',
    'data-opacity': 'opacity',
};
const STYLE_SELECTOR = Object.keys(STYLE_ATTRS).map(a => '[' + a + ']').join(',');

function styleOne(el) {
    for (const attr in STYLE_ATTRS) {
        const v = el.getAttribute(attr);
        if (v !== null) el.style.setProperty(STYLE_ATTRS[attr], v);
    }
}

// applyStyles styles root (when it carries the attributes) and everything in it.
export function applyStyles(root) {
    if (!root || root.nodeType !== 1) return;
    if (root.matches && root.matches(STYLE_SELECTOR)) styleOne(root);
    if (root.querySelectorAll) root.querySelectorAll(STYLE_SELECTOR).forEach(styleOne);
}

if (typeof document !== 'undefined' && document.documentElement && typeof MutationObserver === 'function') {
    applyStyles(document.documentElement);
    new MutationObserver(records => {
        for (const r of records) {
            if (r.type === 'attributes') {
                styleOne(r.target);
                continue;
            }
            r.addedNodes.forEach(applyStyles);
        }
    }).observe(document.documentElement, {
        childList: true, subtree: true, attributes: true, attributeFilter: Object.keys(STYLE_ATTRS),
    });
}
