package source

import (
	"bytes"
	"database/sql"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tonym128/dashd/internal/model"
)

// AntigravityParser reads one conversation database.
//
// Antigravity records each conversation as a SQLite file whose `steps` table
// carries protobuf blobs. The `idx` column is monotonic, which makes it a
// natural resume cursor: a later scan reads only the steps that appeared since,
// rather than re-decoding a few hundred blobs every time.
type AntigravityParser struct {
	// labels are model labels read from the conversation's own gen_metadata,
	// which take precedence over agyModelNames.
	labels map[int32]string
}

// Step type and status constants, as they appear in the `steps` table.
const (
	agyStepLLM1  = 15
	agyStepLLM2  = 23
	agyStepTool  = 132
	agyStepError = 7
	// Field numbers inside the step metadata and usage sub-messages.
	agyMetaStartTS    = 1
	agyMetaEndTS      = 8
	agyMetaToolDesc   = 4
	agyMetaUsage      = 9
	agyUsageModel     = 1
	agyUsageInput     = 2
	agyUsageOutput    = 3
	agyUsageCacheRd   = 5
	agyUsageReasoning = 9
)

// agyModelNames maps the model ids Antigravity uses to the display labels the
// rest of the system refers to them by.
//
// An id missing from this map is a model released after this build. It is named
// plainly and counted as unpriced rather than being guessed at, so the cost
// shows as unknown instead of silently as zero.
//
// Entries are checked against the labels and API ids conversations record in
// gen_metadata; an id no conversation confirms does not belong here.
// 1196 and 1322 are "tiered" API ids that carry no effort label.
var agyModelNames = map[int32]string{
	342:  "Gemini 3.1 Flash Lite",
	1016: "Gemini 3.1 Pro (High)",
	1020: "Gemini 3.5 Flash (Medium)",
	1026: "Claude Opus 4.6 (Thinking)",
	1035: "Claude Sonnet 4.6 (Thinking)",
	1036: "Gemini 3.1 Pro (Low)",
	1071: "Gemini 3.6 Flash (High)",
	1073: "Gemini 3.6 Flash (Low)",
	1196: "Gemini 3.6 Flash",
	1264: "Gemini 3.6 Flash (High)",
	1266: "Gemini 3.6 Flash (Low)",
	1300: "Gemini 3.7 Flash (Low)",
	1318: "Gemini 3.8 Flash (High)",
	1319: "Gemini 3.8 Flash (Medium)",
	1320: "Gemini 3.8 Flash (Low)",
	1322: "Gemini 3.8 Flash",
	1400: "Claude Opus 5.5 (Low)",
	1401: "Claude Opus 5.5 (Medium)",
	1402: "Claude Opus 5.5 (High)",
	1403: "Claude Sonnet 5.5 (Low)",
	1404: "Claude Sonnet 5.5 (Medium)",
	1405: "Claude Sonnet 5.5 (High)",
	1416: "Gemini 4 Argon (Low)",
	1417: "Gemini 4 Argon (High)",
	1418: "Gemini 4 Argon (Medium)",
	// Read from a conversation's gen_metadata, which pairs
	// MODEL_PLACEHOLDER_M526 with this label and the API id gemini-4-hydrogen,
	// and M533 with gemini-4-neon.
	1526: "Gemini 4 Hydrogen (Medium)",
	1530: "Gemini 4 Hydrogen (High)",
	1533: "Gemini 4 Neon (Medium)",
}

func NewAntigravityParser() Parser { return &AntigravityParser{} }

func (p *AntigravityParser) Agent() string { return model.AgentAgy }

// SessionUID is the database file's stem: Antigravity names each conversation
// database after the conversation.
func (p *AntigravityParser) SessionUID(path string) string { return stem(path) }

func (p *AntigravityParser) Parse(path string, prev model.ScanState, pricer *Pricer) (model.SessionWrite, model.ScanState, error) {
	uid := stem(path)
	size, mtime, err := StatSource(path)
	if err != nil {
		size = fileSize(path)
		mtime = modTime(path)
	}
	next := model.ScanState{
		Path: path, Agent: model.AgentAgy, Cursor: model.CursorRowID,
		SessionUID: uid, ModTime: mtime, Offset: prev.Offset,
		// Size is half of the scanner's "has this changed" check. Left at zero
		// the conversation looks changed on every pass and its steps are
		// re-decoded every time.
		Size: size,
	}

	db, err := openReadOnly(path)
	if err != nil {
		return model.SessionWrite{}, next, fmt.Errorf("open %s: %w", path, err)
	}
	defer db.Close()

	project := agyReadWorkspace(db)
	p.labels = agyLabelsFromGenMetadata(db)

	b := newSessionBuilder(uid, model.AgentAgy, project)
	// Only steps past the cursor. A cursor of zero reads the whole conversation;
	// otherwise this is an increment and the caller appends it.
	rows, err := db.Query(`
		SELECT idx, step_type, status, metadata
		FROM steps WHERE idx > ? ORDER BY idx`, prev.Offset)
	if err != nil {
		return model.SessionWrite{}, next, fmt.Errorf("read steps of %s: %w", path, err)
	}
	defer rows.Close()

	var maxIdx int64 = prev.Offset
	for rows.Next() {
		var idx int64
		var stepType int
		var status int
		var metadata []byte
		if err := rows.Scan(&idx, &stepType, &status, &metadata); err != nil {
			return model.SessionWrite{}, next, err
		}
		if idx > maxIdx {
			maxIdx = idx
		}
		p.consumeStep(b, idx, stepType, status, metadata, pricer)
	}
	if err := rows.Err(); err != nil {
		return model.SessionWrite{}, next, err
	}
	next.Offset = maxIdx
	return b.build(path), next, nil
}

func (p *AntigravityParser) consumeStep(b *sessionBuilder, idx int64, stepType, status int, metadata []byte, pricer *Pricer) {
	if len(metadata) == 0 {
		return
	}
	// One decode of the metadata serves every field this step needs. Asking for
	// the fields one at a time meant re-scanning and re-copying the whole blob
	// four times per step, which was the single most expensive thing in a scan.
	fields := ProtoFields(metadata)

	startSec, hasStart := ProtoTimestamp(fieldBytes(fields, agyMetaStartTS))
	endSec, hasEnd := ProtoTimestamp(fieldBytes(fields, agyMetaEndTS))
	stepSeconds := 0.0
	if hasStart && hasEnd && endSec > startSec {
		stepSeconds = float64(endSec - startSec)
		// A step cannot plausibly have taken ten minutes; anything larger is a
		// clock artefact or an idle period, not a response.
		if stepSeconds > 600 {
			stepSeconds = 0
		}
	}

	var stepStart time.Time
	if hasStart {
		stepStart = time.Unix(startSec, 0).UTC()
		b.observeTime(tsStr(stepStart))
	}

	switch stepType {
	case agyStepLLM1, agyStepLLM2:
		usageBlob := fieldBytes(fields, agyMetaUsage)
		if len(usageBlob) == 0 {
			return
		}
		u := ProtoVarints(usageBlob)
		if len(u) == 0 {
			// The usage sub-message decoded to no fields at all: a varint that
			// never terminates, or a body truncated inside its own declared
			// length. That is a corrupt blob rather than a call that spent
			// nothing, and it must not become a row — a zero-token call would
			// pad the call count with a call that never happened. This is the
			// same truncation the length check above handles, one level down.
			return
		}

		modelID := int32(u[agyUsageModel])
		// What Antigravity recorded wins; the built-in table only covers
		// conversations that recorded no label for this id.
		modelName, known := p.labels[modelID]
		if !known {
			modelName, known = agyModelNames[modelID]
		}
		if !known {
			modelName = fmt.Sprintf("Antigravity Model %d", modelID)
		}
		// Antigravity's input and cache-read counters are disjoint buckets
		// rather than a total and a part of it, so they are summed and never
		// subtracted — the opposite of the Gemini convention above.
		input := clampNonNeg(u[agyUsageInput])
		generated := clampNonNeg(u[agyUsageOutput])
		cacheRead := clampNonNeg(u[agyUsageCacheRd])
		reasoning := clampNonNeg(u[agyUsageReasoning])
		visible, reasoningOut := visibleOutput(generated, reasoning)

		c := model.Call{
			Model:           Hyphenate(modelName),
			Time:            stepStart,
			InputTokens:     int(input),
			OutputTokens:    int(visible),
			CacheReadTokens: int(cacheRead),
			ReasoningTokens: int(reasoningOut),
			LLMSeconds:      stepSeconds,
			CallKey:         fmt.Sprintf("step%d", idx),
		}
		// The whole generated count is billed at the output rate, not just the
		// itemised non-reasoning remainder above.
		priceGenerated(pricer, &c, int(generated))
		b.addCall(c)

	case agyStepTool:
		desc := fieldBytes(fields, agyMetaToolDesc)
		if len(desc) == 0 {
			return
		}
		name := ProtoString(desc, 2)
		if name == "" {
			return
		}
		b.addTool(model.ToolCall{
			Tool:    name,
			Time:    stepStart,
			Seconds: stepSeconds,
			IsError: status == agyStepError,
		})
	}
}

// agyReadWorkspace finds the conversation's working directory.
//
// The authoritative answer is the conversation's own metadata: the "main" row of
// trajectory_metadata_blob carries the workspace as a file:// URI in field 1.1
// (repeated in field 7), which both the CLI and the IDE write. Only a database
// without it falls back to looking through step payloads.
//
// A conversation with no workspace at all, such as a headless one-shot prompt,
// reports an empty one rather than a guess.
func agyReadWorkspace(db *sql.DB) string {
	if ws := agyMetadataWorkspace(db); ws != "" {
		return ws
	}
	return agyStepWorkspace(db)
}

// agyMetadataWorkspace reads the workspace URI from trajectory_metadata_blob.
func agyMetadataWorkspace(db *sql.DB) string {
	var blob []byte
	if err := db.QueryRow(
		`SELECT data FROM trajectory_metadata_blob WHERE id = 'main'`).Scan(&blob); err != nil {
		// No such table (an older writer) or no row: not an error, just no answer.
		return ""
	}
	for _, path := range [][]int32{{1, 1}, {7}} {
		if ws := agyWorkspaceFromURI(protoPath(blob, path)); ws != "" {
			return ws
		}
	}
	return ""
}

// agyWorkspaceFromURI turns a file:// URI into a clean absolute path, or "" if
// the value is not one.
func agyWorkspaceFromURI(raw []byte) string {
	s := string(raw)
	if !strings.HasPrefix(s, "file://") {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	return cleanWorkspacePath(u.Path)
}

// cleanWorkspacePath accepts only what looks like a directory path: absolute,
// one line, printable and of sane length. File contents that happen to start
// with "/" — a C comment, say — fail every one of these.
func cleanWorkspacePath(p string) string {
	if len(p) < 2 || len(p) > 1024 || p[0] != '/' || strings.HasPrefix(p, "//") {
		return ""
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f || r == utf8.RuneError {
			return ""
		}
	}
	return strings.TrimRight(p, "/")
}

// protoPath follows nested length-delimited fields and returns the last one's
// bytes, or nil if any step is missing.
func protoPath(data []byte, path []int32) []byte {
	raw := data
	for _, field := range path {
		f, found := ProtoField(raw, field, 2)
		if !found {
			return nil
		}
		raw = f.Bytes
	}
	return raw
}

// agyStepWorkspace is the fallback for databases without trajectory metadata.
//
// Which step submessage holds the workspace depends on the front-end that wrote
// the conversation, so the known paths are tried and the most frequent answer
// wins. Step payload field 140.1.2 is deliberately not among them: it is a file
// tool's argument, holding the file's path or even its contents, and counting
// it made the most-edited file — or a source file's text — the "project".
func agyStepWorkspace(db *sql.DB) string {
	paths := [][]int32{
		{28, 2},
		{19, 12, 1, 42, 11, 1},
	}
	counts := map[string]int{}

	rows, err := db.Query("SELECT step_payload FROM steps WHERE step_payload IS NOT NULL")
	if err != nil {
		return ""
	}
	defer rows.Close()
	for rows.Next() {
		var blob []byte
		if err := rows.Scan(&blob); err != nil || len(blob) == 0 {
			continue
		}
		for _, path := range paths {
			if v := cleanWorkspacePath(string(protoPath(blob, path))); v != "" {
				counts[v]++
			}
		}
	}
	if len(counts) == 0 {
		return ""
	}
	best, bestCount := "", -1
	for path, n := range counts {
		if n > bestCount || (n == bestCount && path < best) {
			best, bestCount = path, n
		}
	}
	return best
}

func fieldBytes(fields map[int32]PBField, num int32) []byte {
	if f, ok := fields[num]; ok && f.Wire == 2 {
		return f.Bytes
	}
	return nil
}

func clampNonNeg(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

var (
	agyPlaceholderRe = regexp.MustCompile(`^MODEL_PLACEHOLDER_M(\d+)$`)
	agyLabelRe       = regexp.MustCompile(`^(Gemini|Claude|GPT)[A-Za-z0-9 .()-]{2,60}$`)
	printableRunRe   = regexp.MustCompile(`[ -~]{4,80}`)
)

// agyLabelsFromGenMetadata reads model labels out of a conversation's
// gen_metadata. Antigravity records each generation's model there as an enum
// name, MODEL_PLACEHOLDER_M<n>, next to its display label; the numeric id in
// the step usage is 1000+n (M418 is 1418, "Gemini 4 Argon (Medium)"). This
// lets a model released after this build be named, and therefore priced,
// without waiting for agyModelNames to learn it. A table that is missing or
// unreadable simply yields nothing.
func agyLabelsFromGenMetadata(db *sql.DB) map[int32]string {
	rows, err := db.Query(`SELECT * FROM gen_metadata LIMIT 2000`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil
	}
	votes := map[int32]map[string]int{}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return agyMajorityLabels(votes)
		}
		for _, v := range vals {
			var b []byte
			switch t := v.(type) {
			case []byte:
				b = t
			case string:
				b = []byte(t)
			default:
				continue
			}
			// The row also carries prompt text, which may mention any model, so
			// a row naming two enums is ignored and the most common label wins.
			placeholders := map[string]bool{}
			label := ""
			for _, run := range printableRunRe.FindAll(b, -1) {
				str := strings.Trim(string(run), "\"*$")
				if m := agyPlaceholderRe.FindStringSubmatch(str); m != nil {
					placeholders[m[1]] = true
				} else if label == "" && agyLabelRe.MatchString(str) && agyLengthPrefixed(b, str) {
					label = str
				}
			}
			if len(placeholders) != 1 || label == "" {
				continue
			}
			for ph := range placeholders {
				n, err := strconv.Atoi(ph)
				if err != nil || n < 0 || n > 100000 {
					continue
				}
				id := int32(1000 + n)
				if votes[id] == nil {
					votes[id] = map[string]int{}
				}
				votes[id][label]++
			}
		}
	}
	return agyMajorityLabels(votes)
}

// agyLengthPrefixed reports whether s appears in b as a protobuf string field:
// preceded by its own length.
func agyLengthPrefixed(b []byte, s string) bool {
	return bytes.Contains(b, append([]byte{byte(len(s))}, s...))
}

// agyMajorityLabels picks the most common label for each id, the
// alphabetically first on a tie so a rescan gives the same answer.
func agyMajorityLabels(votes map[int32]map[string]int) map[int32]string {
	out := make(map[int32]string, len(votes))
	for id, labels := range votes {
		best, bestN := "", 0
		for l, n := range labels {
			if n > bestN || n == bestN && l < best {
				best, bestN = l, n
			}
		}
		out[id] = best
	}
	return out
}
