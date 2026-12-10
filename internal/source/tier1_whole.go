package source

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/tonym128/dashd/internal/model"
)

// The Tier 1 agents whose session is one JSON document rewritten whole as it
// grows: Cline and its forks (Roo Code, Kilo Code), Factory Droid and Kiro.
//
// UNVERIFIED: written from public documentation and other trackers' parsers;
// see Unverified.

// maxWholeFileBytes caps a whole-document read.
const maxWholeFileBytes = 256 << 20

// wholeParser reads a file that is rewritten whole, so every change is
// re-read in full and replaces the session.
type wholeParser struct {
	agent string
	uid   func(path string) string
	// read fills the builder from the document. It is handed the raw bytes,
	// already known to be complete JSON.
	read func(b *sessionBuilder, raw []byte, path string, pricer *Pricer) error
}

func (p *wholeParser) Agent() string                 { return p.agent }
func (p *wholeParser) SessionUID(path string) string { return p.uid(path) }

// Parse implements Parser.
//
// A document caught half-written is not an error: nothing is returned and no
// cursor saved, so the next pass reads it again once it is whole.
func (p *wholeParser) Parse(path string, prev model.ScanState, pricer *Pricer) (model.SessionWrite, model.ScanState, error) {
	size, mtime, err := StatSource(path)
	if err != nil {
		return model.SessionWrite{}, prev, err
	}
	if size > maxWholeFileBytes {
		return model.SessionWrite{}, prev, fmt.Errorf("%s is %d bytes, above the %d-byte cap for a whole-file read", path, size, maxWholeFileBytes)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return model.SessionWrite{}, prev, err
	}
	raw = trimBOM(raw)
	if !json.Valid(raw) {
		return model.SessionWrite{}, prev, nil
	}
	uid := p.uid(path)
	b := newSessionBuilder(uid, p.agent, "")
	if err := p.read(b, raw, path, pricer); err != nil {
		return model.SessionWrite{}, prev, fmt.Errorf("read %s: %w", path, err)
	}
	next := model.ScanState{
		Path: path, Agent: p.agent, Cursor: model.CursorWhole, SessionUID: uid,
		// Offset only has to be non-zero for the scanner's unchanged-file
		// check to apply; the whole file is read either way.
		Offset: max(size, 1), Size: size, ModTime: mtime,
	}
	return b.build(path), next, nil
}

func trimBOM(b []byte) []byte {
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		return b[3:]
	}
	return b
}

// ---------------------------------------------------------------- Cline family

// NewClineParser reads Cline's tasks, <VS Code globalStorage>/
// saoudrizwan.claude-dev/tasks/<task>/ui_messages.json.
func NewClineParser() Parser { return newClineFamily(model.AgentCline) }

// NewRooParser reads Roo Code's tasks (rooveterinaryinc.roo-cline), which
// keep Cline's layout.
func NewRooParser() Parser { return newClineFamily(model.AgentRoo) }

// NewKiloCodeParser reads the Kilo Code extension's tasks
// (kilocode.kilo-code), which keep Cline's layout. Kilo CLI is read from its
// database instead; see NewKiloCLIParser.
func NewKiloCodeParser() Parser { return newClineFamily(model.AgentKilo) }

func newClineFamily(agent string) Parser {
	return &wholeParser{
		agent: agent,
		uid:   func(path string) string { return agent + ":" + parentDir(path) },
		read:  readClineTask,
	}
}

// historyModel is the <model> Roo and Kilo Code record in the environment
// details of the conversation history.
var historyModel = regexp.MustCompile(`<model>\s*([^<\s][^<]*?)\s*</model>`)

// readClineTask reads ui_messages.json: one api_req_started entry per
// request, whose text is itself JSON holding the counts. tokensIn excludes
// cache reads, which are reported beside it.
func readClineTask(b *sessionBuilder, raw []byte, path string, pricer *Pricer) error {
	var msgs []map[string]any
	if err := json.Unmarshal(raw, &msgs); err != nil {
		return err
	}
	fallback := ""
	if hist, err := os.ReadFile(filepath.Join(filepath.Dir(path), "api_conversation_history.json")); err == nil {
		if all := historyModel.FindAllSubmatch(hist, -1); len(all) > 0 {
			fallback = string(all[len(all)-1][1])
		}
	}
	current := ""
	sameMS := map[int64]int{}
	for _, m := range msgs {
		if id := str(asMap(m["modelInfo"]), "modelId"); id != "" {
			current = id
		}
		if !strings.EqualFold(firstNonEmpty(str(m, "say"), str(m, "type")), "api_req_started") {
			continue
		}
		var req map[string]any
		if json.Unmarshal([]byte(str(m, "text")), &req) != nil {
			continue
		}
		ts := anyTime(m["ts"])
		ms := ts.UnixMilli()
		// Keyed by the request's own time, not its position: deleting
		// messages or restoring a checkpoint removes entries, and every
		// request after the edit would otherwise move.
		key := "ts:" + strconv.FormatInt(ms, 10) + ":" + strconv.Itoa(sameMS[ms])
		sameMS[ms]++
		c := model.Call{
			Model: firstNonEmpty(current, str(req, "model"), fallback, "unknown"), Time: ts, CallKey: key,
			InputTokens:      int(num(req, "tokensIn")),
			OutputTokens:     int(num(req, "tokensOut")),
			CacheReadTokens:  int(num(req, "cacheReads")),
			CacheWriteTokens: int(num(req, "cacheWrites")),
		}
		price(pricer, &c)
		b.addCall(c)
	}
	return nil
}

// ---------------------------------------------------------------- Factory Droid

// NewDroidParser reads Factory Droid's session settings,
// ~/.factory/sessions/<...>/<session>.settings.json, which hold the session's
// running token totals. They become one call per session, replaced as the
// totals grow. Thinking is reported beside output and billed as output.
func NewDroidParser() Parser {
	return &wholeParser{
		agent: model.AgentDroid,
		uid: func(path string) string {
			return model.AgentDroid + ":" + strings.TrimSuffix(filepath.Base(path), ".settings.json")
		},
		read: readDroidSettings,
	}
}

func readDroidSettings(b *sessionBuilder, raw []byte, path string, pricer *Pricer) error {
	var s map[string]any
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	u := asMap(s["tokenUsage"])
	if len(u) == 0 {
		return nil
	}
	ts := anyTime(s["providerLockTimestamp"])
	if ts.IsZero() {
		ts = modTime(path).UTC()
	}
	cwd, sidecarModel := droidSidecar(strings.TrimSuffix(path, ".settings.json") + ".jsonl")
	b.setProject(cwd)
	c := model.Call{
		Model: firstNonEmpty(str(s, "model"), sidecarModel, "unknown"), Time: ts, CallKey: "total",
		InputTokens:      int(num(u, "inputTokens")),
		OutputTokens:     int(num(u, "outputTokens")),
		CacheWriteTokens: int(num(u, "cacheCreationTokens")),
		CacheReadTokens:  int(num(u, "cacheReadTokens")),
		ReasoningTokens:  int(num(u, "thinkingTokens")),
	}
	priceGenerated(pricer, &c, c.OutputTokens+c.ReasoningTokens)
	b.addCall(c)
	return nil
}

// droidSidecar reads the working directory and model from the session's
// message log beside its settings, looking only at the first lines.
func droidSidecar(path string) (cwd, modelName string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	for i := 0; i < 20 && sc.Scan(); i++ {
		var d map[string]any
		if json.Unmarshal(sc.Bytes(), &d) != nil {
			continue
		}
		cwd = firstNonEmpty(cwd, str(d, "cwd"))
		modelName = firstNonEmpty(modelName, str(d, "model"))
		if cwd != "" && modelName != "" {
			break
		}
	}
	return cwd, modelName
}

// ---------------------------------------------------------------- Kiro

// NewKiroParser reads Kiro CLI's sessions, ~/.kiro/sessions/cli/<id>.json.
// Each user turn's metadata carries the request's token counts when Kiro
// recorded them; turns without counts are left out rather than estimated.
func NewKiroParser() Parser {
	return &wholeParser{
		agent: model.AgentKiro,
		uid:   func(path string) string { return model.AgentKiro + ":" + stem(path) },
		read:  readKiroSession,
	}
}

func readKiroSession(b *sessionBuilder, raw []byte, path string, pricer *Pricer) error {
	var s map[string]any
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	b.setProject(str(s, "cwd"))
	state := asMap(s["session_state"])
	modelName := str(asMap(asMap(state["rts_model_state"])["model_info"]), "model_id")
	fallback := anyTime(s["updated_at"])
	for i, t := range asSlice(asMap(state["conversation_metadata"])["user_turn_metadatas"]) {
		turn := asMap(t)
		in := firstNum(turn, "input_tokens", "inputTokens")
		out := firstNum(turn, "output_tokens", "outputTokens")
		ts := anyTime(firstNonEmptyAny(turn, "request_end_time", "requestEndTime", "request_start_time", "requestStartTime"))
		if ts.IsZero() {
			ts = fallback
		}
		c := model.Call{Model: firstNonEmpty(modelName, "unknown"), Time: ts, CallKey: "turn:" + strconv.Itoa(i),
			InputTokens: int(in), OutputTokens: int(out)}
		price(pricer, &c)
		b.addCall(c)
	}
	return nil
}

func firstNum(m map[string]any, keys ...string) int64 {
	for _, k := range keys {
		if _, ok := m[k]; ok {
			return num(m, k)
		}
	}
	return 0
}

func firstNonEmptyAny(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil && v != "" {
			return v
		}
	}
	return nil
}
