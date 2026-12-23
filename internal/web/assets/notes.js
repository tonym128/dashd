// Dated notes on the spending chart: the markers daily.js puts on its rows, the
// bubble with their text, and the list and form below the chart.

import { escapeHtml, dashdRefreshers } from './util.js';
import { displayNameFromPath } from './format.js';
import { currentFilterParams } from './links.js';

// What a marker's bubble and label spell out; the list has every note.
const NOTES_SPELLED_OUT = 5;

let chartNotes = [];
const noteListeners = [];

// onNotesChange calls fn when the notes in view have changed.
export function onNotesChange(fn) {
    noteListeners.push(fn);
}

// notesByDay is the notes in view, by their YYYY-MM-DD.
export function notesByDay() {
    const days = new Map();
    chartNotes.forEach(n => days.set(n.day, [...(days.get(n.day) || []), n]));
    return days;
}

function noteAbout(n) {
    if (!n.scope) return '';
    return `${n.scope} ${n.scope === 'project' ? displayNameFromPath(n.name) : n.name}`;
}

// The notes of one marker as lines of plain text.
function noteLines(notes) {
    const lines = notes.slice(0, NOTES_SPELLED_OUT)
        .map(n => `${n.day}: ${n.text}${n.scope ? ` (${noteAbout(n)})` : ''}`);
    const more = notes.length - lines.length;
    return more > 0 ? [...lines, `and ${more} more, listed below the chart`] : lines;
}

// noteCell is the marker column of one chart row: one marker however many notes
// the row's day, week or month has, or an empty cell that keeps the bars aligned.
export function noteCell(notes, label) {
    if (!notes || !notes.length) return '<span class="note-cell"></span>';
    const n = notes.length;
    const said = `${n} note${n === 1 ? '' : 's'} on ${label}. ${noteLines(notes).join('. ')}`;
    return `<span class="note-cell"><button type="button" class="note-marker"
        data-note-ids="${escapeHtml(notes.map(x => x.id).join(' '))}" aria-label="${escapeHtml(said)}"><svg viewBox="0 0 10 12" aria-hidden="true"><path d="M1.5 1v10.5M1.5 1.5h7l-2 2.5 2 2.5h-7"/></svg>${n > 1 ? n : ''}</button></span>`;
}

export function setupChartNotes() {
    const el = id => document.getElementById(id);
    const box = el('chart-notes');
    const list = el('chart-notes-list');
    const details = el('chart-notes-details');
    const chart = el('daily-chart-content');
    if (!box || !list || !details || !chart) return;
    const form = el('chart-note-form');
    const addBtn = el('chart-note-add');
    let access = {};
    let editing = '';
    let request = 0;
    let opened = false;

    function show(notes, failed) {
        chartNotes = notes;
        const canEdit = !!(access.can_edit && form);
        box.hidden = !notes.length && !canEdit && !failed;
        details.hidden = !notes.length && !failed;
        el('chart-notes-count').textContent = failed ? '' : String(notes.length);
        // Newest first: the change being looked at is usually a recent one.
        list.innerHTML = failed ? '<li>Could not load the notes.</li>' : [...notes].reverse().map(n => `
            <li id="${escapeHtml(n.id)}" tabindex="-1">
                <time datetime="${escapeHtml(n.day)}">${escapeHtml(n.day)}</time>
                <span class="note-text">${escapeHtml(n.text)}</span>
                ${n.scope ? `<span class="badge" title="${escapeHtml(n.name)}">${escapeHtml(noteAbout(n))}</span>` : ''}
                ${canEdit ? `<span class="admin-actions">
                    <button type="button" class="btn-ghost" data-edit-note="${escapeHtml(n.id)}" aria-label="Edit note: ${escapeHtml(n.text)}">Edit</button>
                    <button type="button" class="btn-ghost btn-danger" data-delete-note="${escapeHtml(n.id)}" aria-label="Delete note: ${escapeHtml(n.text)}">Delete</button>
                </span>` : ''}
            </li>`).join('');
        // A few notes start open; after that it stays as the reader left it.
        if (!opened && notes.length) {
            opened = true;
            details.open = notes.length <= NOTES_SPELLED_OUT;
        }
        noteListeners.forEach(fn => fn());
    }

    async function load() {
        const mine = ++request;
        let doc = null;
        try {
            const resp = await fetch('/api/notes?' + currentFilterParams().toString(), { headers: { 'Accept': 'application/json' } });
            if (resp.ok) doc = await resp.json();
        } catch (_) { /* shown as a failure below */ }
        // A slower answer for an earlier filter must not replace this one.
        if (mine !== request) return;
        if (doc) access = doc;
        show((doc && doc.notes) || [], !doc);
    }
    load();
    // Set up before the chart, so the chart redraws for a new filter without
    // the last one's notes.
    dashdRefreshers.push(quiet => { if (!quiet) chartNotes = []; load(); });

    // ── The bubble ──
    // Its own element rather than the chart tooltip, so that the pointer can
    // move onto it, and fixed so the card's edge does not cut it off.
    const tip = el('chart-note-tip');
    let hideTimer = null;
    let tipFor = null;
    const markerAt = event => event.target.closest && event.target.closest('.note-marker');
    const markerNotes = marker => {
        const ids = marker.dataset.noteIds.split(' ');
        return chartNotes.filter(n => ids.includes(n.id));
    };
    function hideTip() {
        clearTimeout(hideTimer);
        if (tip) tip.hidden = true;
    }
    function hideTipSoon() {
        clearTimeout(hideTimer);
        hideTimer = setTimeout(hideTip, 200);
    }
    function showTip(marker) {
        if (!tip) return;
        clearTimeout(hideTimer);
        tipFor = marker;
        tip.textContent = noteLines(markerNotes(marker)).join('\n');
        tip.hidden = false;
        placeTip();
    }
    function placeTip() {
        if (!tip || tip.hidden) return;
        const marker = tipFor;
        const at = marker.getBoundingClientRect();
        const size = tip.getBoundingClientRect();
        const left = Math.max(10, Math.min(at.left, document.documentElement.clientWidth - size.width - 10));
        const below = at.bottom + 4;
        const top = below + size.height > window.innerHeight ? Math.max(10, at.top - size.height - 4) : below;
        tip.style.left = left + 'px';
        tip.style.top = top + 'px';
    }
    ['mouseover', 'focusin'].forEach(type => chart.addEventListener(type, e => {
        const marker = markerAt(e);
        if (marker) showTip(marker);
    }));
    ['mouseout', 'focusout'].forEach(type => chart.addEventListener(type, e => {
        if (markerAt(e)) hideTipSoon();
    }));
    if (tip) {
        tip.addEventListener('mouseenter', () => clearTimeout(hideTimer));
        tip.addEventListener('mouseleave', hideTipSoon);
    }
    document.addEventListener('keydown', e => { if (e.key === 'Escape') hideTip(); });
    // Focusing a marker can scroll it into view, so the bubble follows.
    if (typeof window.addEventListener === 'function') window.addEventListener('scroll', placeTip, { passive: true });
    noteListeners.push(hideTip);

    // A marker leads to its notes in the list.
    chart.addEventListener('click', e => {
        const marker = markerAt(e);
        const notes = marker ? markerNotes(marker) : [];
        const item = notes.length ? el(notes[notes.length - 1].id) : null;
        if (!item) return;
        details.open = true;
        item.focus();
        hideTip();
    });

    // ── Adding, editing and deleting, for those the server lets ──
    if (!form || !addBtn) return;
    const field = name => el('chart-note-' + name);
    const say = msg => { if (typeof window.showDashdToast === 'function') window.showDashdToast(msg); };

    function paintScope() {
        const scope = field('scope').value;
        field('name-field').hidden = !scope;
        field('name').required = !!scope;
        const known = scope === 'developer' ? access.developers || []
            : Array.from((scope && el(scope) || {}).options || []).map(o => o.value);
        field('names').innerHTML = known.map(v => `<option value="${escapeHtml(v)}"></option>`).join('');
    }

    function openForm(note) {
        editing = note ? note.id : '';
        const from = note || { day: access.today || '', text: '', scope: '', name: '' };
        ['day', 'text', 'scope', 'name'].forEach(k => { field(k).value = from[k]; });
        field('day').max = access.today || '';
        field('error').hidden = true;
        paintScope();
        form.hidden = false;
        addBtn.setAttribute('aria-expanded', 'true');
        field('text').focus();
    }

    function closeForm() {
        editing = '';
        form.hidden = true;
        addBtn.setAttribute('aria-expanded', 'false');
        addBtn.focus();
    }

    addBtn.addEventListener('click', () => (form.hidden || editing ? openForm() : closeForm()));
    field('cancel').addEventListener('click', closeForm);
    field('scope').addEventListener('change', () => { field('name').value = ''; paintScope(); });

    form.addEventListener('submit', async e => {
        e.preventDefault();
        const body = { action: editing ? 'update' : 'create', id: editing };
        ['day', 'text', 'scope', 'name'].forEach(k => { body[k] = field(k).value.trim(); });
        if (!body.scope) body.name = '';
        try {
            const saved = (await window.dashdPost('/api/admin/notes', body)).note;
            closeForm();
            await load();
            say(chartNotes.some(n => n.id === saved.id) ? 'Note saved' : 'Note saved; the current filters leave it out');
        } catch (err) {
            field('error').textContent = 'Could not save: ' + err.message;
            field('error').hidden = false;
        }
    });

    list.addEventListener('click', async e => {
        const btn = e.target.closest('[data-edit-note], [data-delete-note]');
        if (!btn) return;
        const note = chartNotes.find(n => n.id === (btn.dataset.editNote || btn.dataset.deleteNote));
        if (!note) return;
        if (btn.dataset.editNote) {
            openForm(note);
            return;
        }
        if (!window.confirm(`Delete the note “${note.text}” of ${note.day}?`)) return;
        try {
            await window.dashdPost('/api/admin/notes', { action: 'delete', id: note.id });
            if (editing === note.id) closeForm();
            await load();
            say('Note deleted');
            addBtn.focus();
        } catch (err) {
            say('Could not delete: ' + err.message);
        }
    });
}
