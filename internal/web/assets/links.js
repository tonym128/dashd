// The filter in the query string: reading it, linking to it narrowed, going to it.

import { escapeHtml } from './util.js';

// The page's own filter (everything in the query string that the server's
// filter understands), so the table always agrees with the rest of the page.
export function currentFilterParams() {
    const src = new URLSearchParams((typeof location !== 'undefined' && location.search) || '');
    const out = new URLSearchParams();
    ['model', 'agent', 'project', 'machine', 'developer', 'tag', 'unpriced', 'range', 'date_from', 'date_to'].forEach(k => {
        src.getAll(k).forEach(v => out.append(k, v));
    });
    return out;
}

// The current view narrowed to some values of one filter.
export function filterLink(key, values) {
    const q = new URLSearchParams((typeof location !== 'undefined' && location.search) || '');
    q.delete(key);
    [].concat(values).forEach(v => q.append(key, v));
    return escapeHtml('/?' + q.toString());
}

// The current view narrowed to one calendar day.
export function dayLink(day) {
    const q = new URLSearchParams((typeof location !== 'undefined' && location.search) || '');
    q.delete('range');
    q.set('date_from', day);
    q.set('date_to', day);
    return escapeHtml('/?' + q.toString());
}

// Go to another filter: in place when app.js is there to do it.
export function dashdGo(url) {
    if (typeof window !== 'undefined' && typeof window.dashdNavigate === 'function') window.dashdNavigate(url);
    else location.href = url;
}
