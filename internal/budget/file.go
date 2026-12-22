package budget

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
)

// Editing a budgets file in place, for the dashboard's Admin view.
//
// People write these files by hand too, so an edit changes only what it is
// about: the order of the keys, the spelling of the numbers and any field this
// version does not know stay as they were. (Whitespace is normalised.)

// ErrChanged means the file is not the one the edit was based on.
var ErrChanged = errors.New("the budgets file has changed since it was read")

// ErrNoBudget means the budget to edit or delete is not in the file.
var ErrNoBudget = errors.New("no budget with that name")

// revisionNone is the revision of a file that does not exist yet.
const revisionNone = "none"

// Document is a budgets file opened for editing.
type Document struct {
	Path string
	// Exists is false for a file that is still to be created.
	Exists bool
	// Revision identifies the contents read; Save refuses to replace others.
	Revision string
	Config   Config
	// Unknown lists fields this version does not know. They are kept, but
	// Parse, and so the proxy, refuses them.
	Unknown []string

	top     object
	entries []object
}

// Open reads the budgets file at path for editing. A missing file is an empty
// document. On an error the document still carries the path and revision, but
// cannot be edited.
func Open(path string) (*Document, error) {
	d := &Document{Path: path, Revision: revisionNone}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return d, nil
	}
	if err != nil {
		return d, err
	}
	d.Exists, d.Revision = true, revisionOf(raw)
	if len(bytes.TrimSpace(raw)) == 0 {
		return d, nil
	}
	top, err := parseObject(raw)
	if err != nil {
		return d, err
	}
	var entries []object
	d.Unknown = top.unknown(Config{}, "")
	if list, ok := top.get("budgets"); ok {
		var items []json.RawMessage
		if err := json.Unmarshal(list, &items); err != nil {
			return d, fmt.Errorf("budgets: %w", err)
		}
		for i, item := range items {
			where := fmt.Sprintf("budget %d", i+1)
			entry, err := parseObject(item)
			if err != nil {
				return d, fmt.Errorf("%s: %w", where, err)
			}
			d.Unknown = append(d.Unknown, entry.unknown(Budget{}, where+": ")...)
			if t, ok := entry.get("throttle"); ok && !isNull(t) {
				throttle, err := parseObject(t)
				if err != nil {
					return d, fmt.Errorf("%s: throttle: %w", where, err)
				}
				d.Unknown = append(d.Unknown, throttle.unknown(Throttle{}, where+": throttle.")...)
			}
			entries = append(entries, entry)
		}
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return d, err
	}
	if err := cfg.Validate(); err != nil {
		return d, err
	}
	d.Config, d.top, d.entries = cfg, top, entries
	return d, nil
}

func revisionOf(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (d *Document) index(name string) int {
	return slices.IndexFunc(d.Config.Budgets, func(b Budget) bool { return b.Name == name })
}

// Put replaces the budget called original, or adds b when original is empty.
// The result must pass Validate; on an error nothing changes.
func (d *Document) Put(original string, b Budget) error {
	budgets := slices.Clone(d.Config.Budgets)
	entries := slices.Clone(d.entries)
	i := len(budgets)
	if original == "" {
		budgets, entries = append(budgets, b), append(entries, nil)
	} else if i = d.index(original); i < 0 {
		return ErrNoBudget
	}
	budgets[i] = b
	if err := (Config{Budgets: budgets}).Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	fields, err := parseObject(raw)
	if err != nil {
		return err
	}
	old := entries[i]
	entry := old.merge(fields, Budget{})
	// The throttle is an object of its own, so its unknown fields are merged
	// one level down.
	if t, ok := old.get("throttle"); ok && !isNull(t) {
		was, err := parseObject(t)
		if err != nil {
			return err
		}
		var now object
		if t, ok := fields.get("throttle"); ok {
			if now, err = parseObject(t); err != nil {
				return err
			}
		}
		if merged := was.merge(now, Throttle{}); len(merged) > 0 {
			entry = entry.set("throttle", merged.bytes())
		}
	}
	entries[i] = entry
	d.Config.Budgets, d.entries = budgets, entries
	return nil
}

// Delete removes the budget called name.
func (d *Document) Delete(name string) error {
	i := d.index(name)
	if i < 0 {
		return ErrNoBudget
	}
	d.Config.Budgets = slices.Delete(slices.Clone(d.Config.Budgets), i, i+1)
	d.entries = slices.Delete(slices.Clone(d.entries), i, i+1)
	return nil
}

// bytes is the document as it will be written.
func (d *Document) bytes() ([]byte, error) {
	list := []byte{'['}
	for i, e := range d.entries {
		if i > 0 {
			list = append(list, ',')
		}
		list = append(list, e.bytes()...)
	}
	list = append(list, ']')
	var out bytes.Buffer
	if err := json.Indent(&out, d.top.set("budgets", list).bytes(), "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// Save replaces the file atomically, so a proxy never reads half of one,
// keeping its permissions and owner. It returns ErrChanged, and writes
// nothing, when the file is no longer the one Open read.
func (d *Document) Save() error {
	raw, err := d.bytes()
	if err != nil {
		return err
	}
	// A symlink stays one: the file it names is what is replaced.
	target := d.Path
	if real, err := filepath.EvalSymlinks(target); err == nil {
		target = real
	} else if _, lerr := os.Lstat(target); lerr == nil {
		return err
	}
	info, err := os.Stat(target)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	exists := err == nil
	mode := fs.FileMode(0o600)
	if exists {
		mode = info.Mode().Perm()
		// Renaming over a file needs no permission on the file itself, so ask.
		f, err := os.OpenFile(target, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		_ = f.Close()
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".budgets-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // fails, harmlessly, once it is renamed
	_, err = tmp.Write(raw)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil && exists {
		err = keepOwner(tmp.Name(), info)
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), mode)
	}
	if err != nil {
		return err
	}
	// As late as possible: an editor takes no lock that could be honoured.
	now := revisionNone
	if cur, err := os.ReadFile(target); err == nil {
		now = revisionOf(cur)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if now != d.Revision {
		return ErrChanged
	}
	if err := os.Rename(tmp.Name(), target); err != nil {
		if errors.Is(err, syscall.EBUSY) {
			return fmt.Errorf("%w (a file mounted on its own into a container cannot be replaced: mount its directory instead)", err)
		}
		return err
	}
	d.Exists, d.Revision = true, revisionOf(raw)
	return nil
}

// ---------------------------------------------------------------- JSON objects

type member struct {
	key string
	val json.RawMessage
}

// object is a JSON object with its keys in the order they were written.
type object []member

func isNull(raw json.RawMessage) bool { return string(bytes.TrimSpace(raw)) == "null" }

func parseObject(raw []byte) (object, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if tok != json.Delim('{') {
		return nil, errors.New("want a JSON object")
	}
	out := object{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := tok.(string)
		if !ok {
			return nil, errors.New("want a JSON object")
		}
		if _, dup := out.get(key); dup {
			// encoding/json would quietly use the last one.
			return nil, fmt.Errorf("%q is set twice", key)
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, err
		}
		out = append(out, member{key, val})
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("there is more after the end of the object")
	}
	return out, nil
}

// get finds a key the way encoding/json does: ignoring case.
func (o object) get(key string) (json.RawMessage, bool) {
	for _, m := range o {
		if strings.EqualFold(m.key, key) {
			return m.val, true
		}
	}
	return nil, false
}

// set returns the object with key set, in its place if it had one.
func (o object) set(key string, val json.RawMessage) object {
	out := slices.Clone(o)
	for i, m := range out {
		if strings.EqualFold(m.key, key) {
			out[i].val = val
			return out
		}
	}
	return append(out, member{key, val})
}

// merge returns the object with every field of the struct like set as in
// fields, or removed when fields lacks it. Other keys stay.
func (o object) merge(fields object, like any) object {
	known := jsonFields(like)
	out := object{}
	for _, m := range o {
		if !known(m.key) {
			out = append(out, m)
		} else if val, ok := fields.get(m.key); ok {
			out = append(out, member{m.key, val})
		}
	}
	for _, m := range fields {
		if _, ok := out.get(m.key); !ok {
			out = append(out, m)
		}
	}
	return out
}

// unknown lists the keys that are no field of the struct like.
func (o object) unknown(like any, prefix string) []string {
	known := jsonFields(like)
	var out []string
	for _, m := range o {
		if !known(m.key) {
			out = append(out, prefix+m.key)
		}
	}
	return out
}

func (o object) bytes() []byte {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	out.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			out.WriteByte(',')
		}
		_ = enc.Encode(m.key) // a string always encodes
		out.WriteByte(':')
		out.Write(m.val)
	}
	out.WriteByte('}')
	return out.Bytes()
}

// jsonFields reports whether a key names a field of a struct's JSON form.
func jsonFields(like any) func(key string) bool {
	t := reflect.TypeOf(like)
	var names []string
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		names = append(names, name)
	}
	return func(key string) bool {
		return slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, key) })
	}
}
