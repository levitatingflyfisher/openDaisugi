package warden

import (
	"fmt"
	"os"

	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pystr"
)

// narrowPrefix is warden.NARROW_PREFIX: it names a deny of the --narrow
// envelope, a persona's warden-envelope.json.
const narrowPrefix = "persona envelope: "

// narrowMaxBytes is warden._NARROW_MAX_BYTES.
const narrowMaxBytes = 1 << 20

// loadNarrow is warden.load_narrow: the --narrow envelope, or why it is
// refused. The reasons are fixed words, the same in every twin.
func loadNarrow(path string) (env *envelope, why string) {
	enc, eerr := pystr.FSEncode(path)
	if eerr != nil {
		return nil, "cannot read " + path
	}
	st, err := os.Lstat(string(enc))
	if err != nil {
		return nil, "cannot read " + path
	}
	if !st.Mode().IsRegular() {
		return nil, path + " is not a regular file"
	}
	if st.Size() > narrowMaxBytes {
		return nil, fmt.Sprintf("%s is larger than %d bytes", path, narrowMaxBytes)
	}
	raw, err := os.ReadFile(string(enc))
	if err != nil {
		return nil, "cannot read " + path
	}
	if exc := catch(func() { env = parseEnvelopeText(decodeText(raw)) }); exc != nil {
		return nil, path + " is not an envelope"
	}
	return env, ""
}

// narrowed is warden._narrowed: the decision once the --narrow envelope has
// had its say. It runs only on a call the first decision let through; a
// deny of its own replaces that decision, named as the persona's. An
// operator's edit is what is checked. A persona deny is hard in every mode,
// as a standing rule is: a persona that only logged under audit would
// narrow nothing.
func (r *runner) narrowed(p *pyjson.Object, isObj bool, d *decision, cwd string) *decision {
	env, why := loadNarrow(*r.narrow)
	if env == nil {
		return hard(r.deny(narrowPrefix + why))
	}
	if !isObj {
		return hard(r.deny(narrowPrefix + "hook payload is not a JSON object"))
	}
	checked := p
	if d.UpdatedInput != nil {
		checked = pyjson.NewObject()
		for _, k := range p.Keys() {
			checked.Set(k, p.Value(k))
		}
		checked.Set("tool_input", d.UpdatedInput)
	}
	second := r.evaluateCall(checked, env, cwd)
	if !second.WouldDeny {
		return d
	}
	out := *second
	out.Reason = narrowPrefix + second.Reason
	out.Allow = false
	return &out
}

// hard is d denied in every mode.
func hard(d *decision) *decision {
	d.Allow = false
	return d
}
