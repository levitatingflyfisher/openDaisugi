package steward

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"daisugi-verify/internal/job"
	"daisugi-verify/internal/pyjson"
)

// Byte limits of the write-back block beyond its schema (S9, S12, S19).
const (
	MaxNoteBytes    = 280
	MaxSummaryBytes = 512
	MaxTitleBytes   = 200
	MaxNextBytes    = 400
	MaxRefBytes     = 300
	MaxRefs         = 20
)

//go:embed writeback.schema.json
var schemaText string

var wbSchema = func() any {
	v, err := pyjson.Loads(schemaText)
	if err != nil {
		panic("writeback.schema.json: " + err.Error())
	}
	if bad := job.CheckSchema(v, "$"); len(bad) > 0 {
		panic("writeback.schema.json: " + bad[0])
	}
	return v
}()

// SchemaText is the write-back block's JSON schema.
func SchemaText() string { return schemaText }

// Writeback is a call's valid write-back block (S18).
type Writeback struct {
	Replies []Reply  `json:"replies"`
	Ledger  []Op     `json:"ledger"`
	Notes   []string `json:"notes"`
	Summary string   `json:"summary"`
	// Raw is the block as stored with the event.
	Raw string `json:"-"`
}

// Reply is one reply to a lead or the owner.
type Reply struct {
	To   string `json:"to"`
	Text string `json:"text"`
}

// Op is one ledger operation. A field left out is nil.
type Op struct {
	Op    string   `json:"op"`
	ID    string   `json:"id,omitempty"`
	Title *string  `json:"title,omitempty"`
	Lead  *string  `json:"lead,omitempty"`
	State *string  `json:"state,omitempty"`
	Next  *string  `json:"next,omitempty"`
	Refs  []string `json:"refs,omitempty"`
}

func (o Op) threadID() int64 {
	n, _ := strconv.ParseInt(strings.TrimPrefix(o.ID, "th-"), 10, 64)
	return n
}

var fence = regexp.MustCompile("(?s)```[A-Za-z0-9_-]*\n(.*?)\n```")

// ParseWriteback reads the block at the end of a call's answer: the last
// fenced block, else the answer as job.ParseAnswer reads it. It returns
// the block, or "" and why it is not valid. exists says whether a thread
// id names a thread.
func ParseWriteback(answer string, exists func(int64) bool) (*Writeback, string) {
	text := answer
	if all := fence.FindAllStringSubmatch(answer, -1); len(all) > 0 {
		text = all[len(all)-1][1]
	}
	v, bad := job.ParseAnswer(text)
	if bad != "" {
		return nil, "the answer holds no JSON block"
	}
	if found := job.ValidateValue(v, wbSchema, "$"); len(found) > 0 {
		return nil, strings.Join(found, "; ")
	}
	raw := pyjson.Canonical(v)
	var wb Writeback
	if err := json.Unmarshal([]byte(raw), &wb); err != nil {
		return nil, "the block does not read: " + err.Error()
	}
	wb.Raw = raw
	if why := wb.check(exists); why != "" {
		return nil, why
	}
	return &wb, ""
}

// check is S19: the rules the schema cannot say.
func (wb *Writeback) check(exists func(int64) bool) string {
	var out []string
	for i, op := range wb.Ledger {
		at := fmt.Sprintf("$.ledger[%d]", i)
		switch op.Op {
		case "open":
			if op.ID != "" {
				out = append(out, at+": an open takes no id; the store names the thread")
			}
			if op.Title == nil || op.Lead == nil {
				out = append(out, at+": an open needs a title and a lead")
			}
		default:
			if op.ID == "" {
				out = append(out, fmt.Sprintf("%s: %s needs the id of a thread", at, op.Op))
			} else if !exists(op.threadID()) {
				out = append(out, fmt.Sprintf("%s: there is no thread %s", at, op.ID))
			}
		}
		if op.Title != nil && len(*op.Title) > MaxTitleBytes {
			out = append(out, fmt.Sprintf("%s.title: longer than %d bytes", at, MaxTitleBytes))
		}
		if op.Next != nil && len(*op.Next) > MaxNextBytes {
			out = append(out, fmt.Sprintf("%s.next: longer than %d bytes", at, MaxNextBytes))
		}
		for j, r := range op.Refs {
			if len(r) > MaxRefBytes || strings.ContainsAny(r, "\n\r") {
				out = append(out, fmt.Sprintf("%s.refs[%d]: longer than %d bytes or more than one line", at, j, MaxRefBytes))
			}
		}
	}
	for i, n := range wb.Notes {
		if len(n) > MaxNoteBytes {
			out = append(out, fmt.Sprintf("$.notes[%d]: %d bytes; a note is at most %d bytes", i, len(n), MaxNoteBytes))
		}
	}
	if len(wb.Summary) > MaxSummaryBytes || strings.ContainsAny(wb.Summary, "\n\r") || strings.TrimSpace(wb.Summary) == "" {
		out = append(out, fmt.Sprintf("$.summary: one line of at most %d bytes", MaxSummaryBytes))
	}
	return strings.Join(out, "; ")
}
