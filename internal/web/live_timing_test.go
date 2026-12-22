package web

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// liveHarness runs live.js and freshness.js on a clock the test moves, with a
// stub EventSource, so minutes of retries and heartbeats take no time and no
// outcome depends on a busy machine.
const liveHarness = `
const fs = require('fs'), vm = require('vm');
let now = 1e6, seq = 0;
const timers = new Map();
const on = {}, winOn = {};
const add = to => (type, fn) => { (to[type] = to[type] || []).push(fn); };
const fire = (from, type, ev) => (from[type] || []).forEach(fn => fn(ev || {}));
const set = (fn, ms, every) => { timers.set(++seq, { fn, at: now + (ms || 0), every }); return seq; };
const button = { textContent: 'Refresh', classList: { toggle() {} } };
const choice = { value: 'live', on: {}, addEventListener(t, fn) { add(this.on)(t, fn); } };
const body = { classList: { contains: () => false } };
const t = { sources: [], refreshes: [], polls: 0, calls: 5, blocked: null, serve: null, works: true };
class EventSource {
  constructor(url) { this.url = url; this.readyState = 0; this.at = now; t.sources.push(this); }
  close() { this.readyState = 2; }
}
const document = {
  visibilityState: 'visible', body, activeElement: body, addEventListener: add(on),
  querySelector: s => s === '.topbar [data-reload]' ? button : t.blocked,
  getElementById: id => id === 'auto-refresh' ? choice : null,
};
const window = { dashboardData: { dataVersion: 'a-1' }, addEventListener: add(winOn) };
const sandbox = { document, window, console, EventSource, URLSearchParams, Promise, Math: Object.create(Math, { random: { value: () => 0 } }),
  Date: { now: () => now }, setTimeout: (f, ms) => set(f, ms), setInterval: (f, ms) => set(f, ms, ms),
  clearTimeout: id => timers.delete(id), clearInterval: id => timers.delete(id),
  fetch: async () => { t.polls++; return { ok: true, json: async () => ({ calls: t.calls }) }; } };
vm.createContext(sandbox);
vm.runInContext(fs.readFileSync(process.argv[2], 'utf8'), sandbox);
const data = window.dashboardData;
window.dashdRefresh = async mayDraw => {
  t.refreshes.push(now);
  if (!t.works || !mayDraw()) return false;
  if (t.serve) data.dataVersion = t.serve;
  vm.runInContext('dashdRefreshers', sandbox).forEach(fn => fn(true));
  return true;
};
Object.assign(t, {
  button, choice, document, body, timers,
  stream: () => t.sources[t.sources.length - 1],
  open: () => t.sources.filter(s => s.readyState !== 2).length,
  say(v) { t.serve = v; t.stream().readyState = 1; t.stream().onmessage({ data: v }); },
  refuse() { t.stream().readyState = 2; t.stream().onerror({}); },
  show(v) { document.visibilityState = v ? 'visible' : 'hidden'; fire(on, 'visibilitychange'); },
  touch: () => fire(on, 'pointermove'),
  pick(v) { choice.value = v; fire(choice.on, 'change'); },
  leave: () => fire(winOn, 'pagehide'), back: () => fire(winOn, 'pageshow', { persisted: true }),
  async pass(ms) {
    for (const end = now + ms; ;) {
      for (let i = 0; i < 10; i++) await null;
      let next = null;
      for (const [id, x] of timers) if (x.at <= end && (!next || x.at < next[1].at)) next = [id, x];
      if (!next) { now = end; return; }
      const [id, x] = next;
      now = Math.max(now, x.at);
      if (x.every) x.at = now + x.every; else timers.delete(id);
      x.fn();
    }
  },
});
vm.runInContext('setupFreshness()', sandbox);
(async () => process.stdout.write(JSON.stringify(await eval('(' + fs.readFileSync(process.argv[3], 'utf8') + ')')(t))))()
  .catch(e => { console.error(e.stack); process.exit(1); });
`

func TestLiveUpdateTiming(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("node is required: ", err)
	}
	for _, tc := range []struct{ name, body, want string }{
		{"the version already shown is not news", `async t => {
			t.say('a-1'); await t.pass(20000); t.say('a-0'); await t.pass(20000);
			return [t.refreshes.length, t.button.textContent]; }`, `[0,"Refresh"]`},
		{"a restarted server is", `async t => { t.say('b-0'); await t.pass(5000); return t.refreshes.length; }`, `1`},
		{"a steady stream of pushes refreshes now and then, and ends up to date", `async t => {
			let n = 1;
			for (let s = 0; s < 60; s++) { t.say('a-' + ++n); await t.pass(1000); }
			const during = t.refreshes.length, gaps = t.refreshes.slice(1).map((x, i) => x - t.refreshes[i]);
			await t.pass(20000);
			return [during >= 3 && during <= 5, Math.min(...gaps) >= 15000, t.button.textContent]; }`, `[true,true,"Refresh"]`},
		{"a busy reader is left alone, told, then refreshed", `async t => {
			t.blocked = {}; t.say('a-2'); await t.pass(30000);
			const held = [t.refreshes.length, t.button.textContent];
			t.blocked = null; await t.pass(3000);
			return [...held, t.refreshes.length, t.button.textContent]; }`, `[0,"Refresh (new data)",1,"Refresh"]`},
		{"a moving pointer holds it back", `async t => {
			t.say('a-2'); for (let i = 0; i < 20; i++) { t.touch(); await t.pass(1000); }
			const held = t.refreshes.length; await t.pass(4000); return [held, t.refreshes.length]; }`, `[0,1]`},
		{"off and timed choices only mark the button", `async t => {
			const out = [];
			for (const v of ['0', '300']) { t.pick(v); t.say('a-2'); await t.pass(50000); out.push(t.refreshes.length, t.button.textContent); }
			t.pick('live'); await t.pass(2000); return [...out, t.refreshes.length]; }`, `[0,"Refresh (new data)",0,"Refresh (new data)",1]`},
		{"a hidden tab gives up its connection and catches up when shown", `async t => {
			t.say('a-1'); t.show(false); await t.pass(5000); const kept = t.open(); await t.pass(3600000);
			const gone = t.open(), work = t.polls + t.refreshes.length;
			t.show(true); const back = t.open(); t.say('a-9'); await t.pass(3000);
			return [kept, gone, work, back, t.refreshes.length]; }`, `[1,0,0,1,1]`},
		{"a quick look at another tab keeps the stream", `async t => {
			t.say('a-1'); t.show(false); await t.pass(3000); t.show(true); await t.pass(20000); return t.sources.length; }`, `1`},
		{"leaving closes it and coming back reopens it", `async t => {
			t.say('a-1'); t.leave(); const left = t.open(); t.back(); return [left, t.open()]; }`, `[0,1]`},
		{"refused, it polls each minute and refreshes on a change", `async t => {
			t.refuse(); for (let i = 0; i < 10; i++) { await t.pass(60000); if (t.open()) t.refuse(); }
			const idle = [t.refreshes.length, t.polls]; t.calls = 6; await t.pass(65000);
			return [...idle, t.refreshes.length, t.sources.length <= 9]; }`, `[0,10,1,true]`},
		{"a stream that goes silent is replaced", `async t => {
			t.say('a-1'); await t.pass(100000); return [t.sources.length, t.sources[0].readyState]; }`, `[2,2]`},
		{"a live stream does not poll", `async t => {
			for (let i = 0; i < 20; i++) { t.say('a-1'); await t.pass(25000); } return [t.polls, t.sources.length]; }`, `[0,1]`},
		{"a failed refresh is retried, slowly", `async t => {
			t.works = false; t.say('a-2'); await t.pass(110000); const tries = t.refreshes.length;
			t.works = true; await t.pass(60000); return [tries, t.refreshes.length, t.button.textContent]; }`, `[2,3,"Refresh"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, s := range map[string]string{"harness.js": liveHarness, "live.js": harnessScript(t, "freshness.js"), "body.js": tc.body} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(node, "harness.js", "live.js", "body.js")
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if !json.Valid(out) || string(out) != tc.want {
				t.Errorf("got %s, want %s", out, tc.want)
			}
		})
	}
}
