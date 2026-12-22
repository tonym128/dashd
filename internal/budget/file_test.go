package budget

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, doc string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "budgets.json")
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func open(t *testing.T, path string) *Document {
	t.Helper()
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestEditingKeepsWhatItIsNotAbout(t *testing.T) {
	path := writeFile(t, `{"note":"ours & theirs","budgets":[
		{"action":"block","name":"a","period":"day","scope":"all","limit_usd":10.50,"owner":"ops"},
		{"name":"b","period":"week","scope":"model","match":"m*","limit_usd":5,"soft_percent":0,"action":"throttle","throttle":{"burst":4,"delay":"2s"}}]}`, 0o640)
	d := open(t, path)
	if got := strings.Join(d.Unknown, "|"); got != "note|budget 1: owner|budget 2: throttle.burst" {
		t.Errorf("unknown: %s", got)
	}
	b := d.Config.Budgets[1]
	b.Name, b.LimitUSD, b.SoftPercent, b.Throttle = "b2", 7, nil, Throttle{MaxPerMinute: 3}
	if err := d.Put("b", b); err != nil {
		t.Fatal(err)
	}
	if err := d.Save(); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	doc := string(raw)
	// The untouched budget keeps its order, its number's spelling and its
	// unknown field; the edited one keeps only what this version cannot know.
	for _, want := range []string{`"ours & theirs"`, `10.50`, `"owner": "ops"`, `"burst": 4`, `"max_per_minute": 3`, `"b2"`} {
		if !strings.Contains(doc, want) {
			t.Errorf("lost %s in:\n%s", want, doc)
		}
	}
	for _, gone := range []string{`"delay"`, `soft_percent`} {
		if strings.Contains(doc, gone) {
			t.Errorf("kept %s in:\n%s", gone, doc)
		}
	}
	if strings.Index(doc, `"action": "block"`) > strings.Index(doc, `"name": "a"`) {
		t.Errorf("keys were reordered:\n%s", doc)
	}
	if fi, _ := os.Stat(path); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", fi.Mode())
	}
	again := open(t, path)
	if again.Revision != d.Revision || again.Config.Budgets[1].LimitUSD != 7 {
		t.Errorf("reread %+v", again)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".budgets-*")); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

func TestCreatingAndDeletingBudgets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budgets.json")
	d := open(t, path)
	b := Budget{Name: "day", Period: PeriodDay, Scope: ScopeAll, LimitUSD: 5, Action: ActionBlock}
	if d.Exists || d.Put("", b) != nil || d.Save() != nil {
		t.Fatal("could not create")
	}
	if fi, _ := os.Stat(path); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("a new file is %v", fi.Mode())
	}
	// What is written is what the proxy accepts.
	if cfg, err := Load(path); err != nil || len(cfg.Budgets) != 1 {
		t.Fatalf("%+v %v", cfg, err)
	}
	d = open(t, path)
	if err := d.Put("", b); err == nil {
		t.Error("a second budget of the same name was accepted")
	}
	if err := d.Put("day", Budget{Name: "day"}); err == nil || d.Config.Budgets[0].LimitUSD != 5 {
		t.Errorf("an invalid edit was applied: %v", err)
	}
	if err := d.Put("nope", b); !errors.Is(err, ErrNoBudget) {
		t.Errorf("edit a missing budget: %v", err)
	}
	if err := d.Delete("nope"); !errors.Is(err, ErrNoBudget) {
		t.Errorf("delete a missing budget: %v", err)
	}
	if d.Delete("day") != nil || d.Save() != nil {
		t.Fatal("could not delete")
	}
	if cfg, err := Load(path); err != nil || len(cfg.Budgets) != 0 {
		t.Errorf("after delete %+v %v", cfg, err)
	}
}

func TestSaveRefusesToOverwriteAnotherEdit(t *testing.T) {
	const other = `{"budgets":[]}`
	b := Budget{Name: "x", Period: PeriodDay, Scope: ScopeAll, LimitUSD: 5, Action: ActionAlert}
	path := writeFile(t, `{}`, 0o600)
	fresh := filepath.Join(t.TempDir(), "new.json")
	for _, p := range []string{path, fresh} {
		d := open(t, p)
		_ = d.Put("", b)
		if err := os.WriteFile(p, []byte(other), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := d.Save(); !errors.Is(err, ErrChanged) {
			t.Errorf("save over another edit: %v", err)
		}
		if raw, _ := os.ReadFile(p); string(raw) != other {
			t.Errorf("the other edit was lost: %s", raw)
		}
	}
}

func TestSaveFollowsSymlinksAndHonoursReadOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks and modes differ on Windows")
	}
	b := Budget{Name: "x", Period: PeriodDay, Scope: ScopeAll, LimitUSD: 5, Action: ActionAlert}
	path := writeFile(t, `{}`, 0o600)
	link := filepath.Join(t.TempDir(), "link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	d := open(t, link)
	if d.Put("", b) != nil || d.Save() != nil {
		t.Fatal("could not save through the link")
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the symlink was replaced by a file")
	}
	if cfg, _ := Load(path); len(cfg.Budgets) != 1 {
		t.Error("the target was not written")
	}
	if os.Getuid() == 0 {
		return // root may write anything
	}
	_ = os.Chmod(path, 0o400)
	d = open(t, path)
	_ = d.Delete("x")
	if err := d.Save(); err == nil {
		t.Error("a read-only file was replaced")
	}
}

func TestOpenRefusesWhatItCannotRewriteFaithfully(t *testing.T) {
	for _, doc := range []string{
		`[]`, `{"budgets":{}}`, `{"budgets":[1]}`, `{"budgets":[]} {}`, `{"budgets":[`,
		`{"budgets":[],"Budgets":[]}`,
		`{"budgets":[{"name":"x"}]}`,
		`{"budgets":[{"name":"x","period":"day","scope":"all","limit_usd":1,"limit_usd":2,"action":"alert"}]}`,
		`{"budgets":[{"name":"x","period":"day","scope":"all","limit_usd":1,"action":"alert","throttle":3}]}`,
	} {
		d, err := Open(writeFile(t, doc, 0o600))
		if err == nil {
			t.Errorf("%s was opened", doc)
		} else if d.Revision == "" || !d.Exists {
			t.Errorf("%s: no revision", doc)
		}
	}
	if d := open(t, writeFile(t, " \n", 0o600)); len(d.Config.Budgets) != 0 {
		t.Error("an empty file is not an empty document")
	}
}

func TestSetConfigKeepsSpendOnlyWhileItMeansTheSame(t *testing.T) {
	c := &clock{t: time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)}
	e, events := newEngine(t, `{"budgets":[
		{"name":"same","period":"day","scope":"all","limit_usd":10,"action":"block"},
		{"name":"moved","period":"day","scope":"all","limit_usd":10,"action":"block"},
		{"name":"gone","period":"day","scope":"all","limit_usd":10,"action":"block"}]}`, c)
	e.Record(Attrs{Agent: "a"}, 12, c.now())
	if !e.Check(Attrs{Agent: "a"}).Block {
		t.Fatal("not blocked")
	}
	if _, err := e.Override("gone", time.Hour, "", ""); err != nil {
		t.Fatal(err)
	}
	*events = nil
	e.SetConfig(mustParse(t, `{"budgets":[
		{"name":"same","period":"day","scope":"all","limit_usd":20,"action":"block"},
		{"name":"moved","period":"day","scope":"agent","match":"a","limit_usd":10,"action":"block"}]}`))
	st := e.Statuses()
	if len(st) != 2 || st[0].SpentUSD != 12 || st[1].SpentUSD != 0 {
		t.Fatalf("%+v", st)
	}
	if e.Check(Attrs{Agent: "a"}).Block {
		t.Error("still blocked under the raised limit")
	}
	// Crossing the raised limit is a new event.
	e.Record(Attrs{Agent: "b"}, 9, c.now())
	if got := kinds(*events); !strings.Contains(got, EventBlocked) {
		t.Errorf("events %q", got)
	}
	// A budget that returns under an old name does not return lifted.
	e.SetConfig(mustParse(t, `{"budgets":[{"name":"gone","period":"day","scope":"all","limit_usd":1,"action":"block"}]}`))
	e.Record(Attrs{}, 2, c.now())
	if !e.Check(Attrs{}).Block {
		t.Error("an override outlived its budget")
	}
	e.SetConfig(Config{})
	if e.Enabled() || e.Check(Attrs{}).Block {
		t.Error("enforcing with no budgets")
	}
}
