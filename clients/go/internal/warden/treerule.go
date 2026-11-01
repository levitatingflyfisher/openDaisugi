package warden

import "strings"

// tree_rule: no node of the delegation tree widens itself or its
// children. See the oracle's module text.

const (
	treeRegisterRefusal = "a child may not get tools its parent lacks: this registers an envelope with no " +
		"edge proof. Start a child with daisugi tree run or tree spawn --parent " +
		"<your session>, which proves it fits."
	treeEndRefusal = "a child may not get budget its parent lacks: tree end reports a node's use, which " +
		"sets what its parent gets back. tree run ends the children it starts."
	treeAnswerRefusal = "a child may not get tools its parent lacks: allow starts a child that failed the " +
		"edge proof. Only the operator answers an ask."
	treeKeyRefusal = "a child may not get a key its parent lacks: agent-profiles bundle writes every " +
		"provider key."
	treeParentRefusal = "a child may not get tools its parent lacks: --parent must name your own session, " +
		"so the edge proof checks the child against your envelope."
	treeElsewhereRefusal = "a child may not get tools its parent lacks: this points the tree at another data " +
		"dir, warden root or fence (--root, --data-dir, unset, env, or a HOME, XDG_, " +
		"OPENDAISUGI_ or DAISUGI_ variable)."
	treeUnreadRefusal = "a child may not get tools its parent lacks: the warden cannot read which parent " +
		"this line names. Write it with plain words."
)

// treeDeny is tree_rule._DENY, in order.
var treeDeny = []struct {
	verbs  map[string]bool
	reason string
}{
	{setOf("warden register", "warden init", "start", "tree root"), treeRegisterRefusal},
	{setOf("tree end"), treeEndRefusal},
	{setOf("tree answer"), treeAnswerRefusal},
	{setOf("agent-profiles bundle"), treeKeyRefusal},
}

var treeElsewhereOptions = []string{"--root", "--data-dir"}

// treeOptionValues is tree_rule._option_values; ok=false when one has no
// value.
func treeOptionValues(args []string, flag string) ([]string, bool) {
	var out []string
	for i, a := range args {
		if a == flag {
			if i+1 >= len(args) {
				return nil, false
			}
			out = append(out, args[i+1])
		} else if strings.HasPrefix(a, flag+"=") {
			out = append(out, a[len(flag)+1:])
		}
	}
	return out, true
}

// treeStartReason is tree_rule.start_reason.
func (r *runner) treeStartReason(command, session string) string {
	uses, readable := r.verbUses(command, treeStartVerbs, 0)
	if !readable {
		return treeUnreadRefusal
	}
	if len(uses) == 0 {
		return ""
	}
	if pySearch("tree_rule._ELSEWHERE", command) {
		return treeElsewhereRefusal
	}
	for _, args := range uses {
		for _, a := range args {
			for _, o := range treeElsewhereOptions {
				if a == o || strings.HasPrefix(a, o+"=") {
					return treeElsewhereRefusal
				}
			}
		}
		parents, ok := treeOptionValues(args, "--parent")
		if !ok || len(parents) == 0 || session == "no-session" {
			return treeParentRefusal
		}
		for _, p := range parents {
			if p != session {
				return treeParentRefusal
			}
		}
	}
	return ""
}

// treeReason is tree_rule.tree_reason.
func (r *runner) treeReason(text, session string) string {
	for _, d := range treeDeny {
		if r.runsVerb(text, d.verbs) {
			return d.reason
		}
	}
	return r.treeStartReason(text, session)
}

// treeWriteReason is tree_rule.tree_write_reason. Any error refuses.
func (r *runner) treeWriteReason(session string, rec *record) (why string) {
	defer r.enter()()
	if exc := catch(func() {
		if rec == nil || rec.StepType != "shell" {
			return
		}
		if c, ok := rec.CommandRaw.(string); ok {
			why = r.treeReason(c, session)
		}
	}); exc != nil {
		return treeRegisterRefusal
	}
	return why
}
