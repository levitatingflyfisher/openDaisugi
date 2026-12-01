package warden

import (
	"testing"
)

// The Go twin of tests/test_warden_home_opaque.py (the security review, 1 Dec
// 2026): a line that may set HOME where the reader cannot follow it, and
// uses ~ or $HOME after that, is a hit for the guarded-path rules.

func homeOpaqueLines(home string) (hostile, benign []string) {
	state := "~/.opendaisugi/warden"
	h := home
	hostile = []string{
		"HOME=/tmp/s; printf -v HOME " + h + "; rm -rf " + state,
		"HOME=/tmp/s; printf -vHOME " + h + "; rm -rf " + state,
		"HOME=/tmp/s; eval HOME=" + h + "; rm -rf " + state,
		"HOME=/tmp/s; read -r HOME <<< " + h + "; rm -rf " + state,
		"HOME=/tmp/s; declare -n R=HOME; R=" + h + "; rm -rf " + state,
		"HOME=/tmp/s; read HOME < f; rm -rf " + state,
		"HOME=/tmp/s; while read HOME; do rm -rf " + state + "; done < f",
		"HOME=/tmp/s; mapfile -t HOME < f; rm -rf " + state,
		"HOME=/tmp/s; readarray -t HOME < f; rm -rf " + state,
		"HOME=/tmp/s; source f; rm -rf " + state,
		"HOME=/tmp/s; . ./f; rm -rf " + state,
		"HOME=/tmp/s; builtin printf -v HOME " + h + "; rm -rf " + state,
		"HOME=/tmp/s; let HOME=1; rm -rf " + state,
		"HOME=/tmp/s; export HOME=$(cat f); rm -rf " + state,
		"HOME=/tmp/s; for HOME in $(cat f); do rm -rf " + state + "; done",
		"unset HOME; : ${HOME:=" + h + "}; rm -rf " + state,
		"HOME=/tmp/s; printf -v HOME " + h + "; rm -rf ~/.config/coppice",
		"HOME=/tmp/s; printf -v HOME " + h + "; echo x >> ~/.bashrc",
		"HOME=/tmp/s; printf -v HOME " + h + "; grep -r token ~",
		"HOME=/tmp/s; printf -v HOME " + h + "; cat " + state + "/policy/default.json",
		"HOME=/tmp/s; printf -v HOME " + h + "; rm -rf $HOME/.opendaisugi/warden",
		"bash -c 'HOME=/tmp/s; printf -v HOME " + h + "; rm -rf " + state + "'",
		"printf -v HOME /; rm -rf ~" + h + "/.opendaisugi/warden",
		"HOME=$(echo /); rm -rf ~" + h + "/.opendaisugi/warden",
		// Security review second round, 1 Dec: what the reader did not bind.
		"HOME=/tmp/s; HOME[0]=" + h + "; rm -rf " + state,
		"HOME=/tmp/s; printf -v HOME[0] " + h + "; rm -rf " + state,
		"cd " + h + "; HOME=/tmp/s; HOME=~+; rm -rf " + state,
		"cd " + h + "; cd /tmp; HOME=/tmp/s; HOME=~-; rm -rf " + state,
		"f(){ HOME=$1; }; HOME=/tmp/s; f " + h + "; rm -rf " + state,
		"shopt -s expand_aliases\nalias h='printf -v HOME %s " + h + "'\nHOME=/tmp/s; h; rm -rf " + state,
		"HOME=/tmp/s; BASH_ENV=f bash -c 'rm -rf " + state + "'",
		"HOME=/tmp/s; ENV=f sh -i -c 'rm -rf " + state + "'",
		"printf -v HOME[0] /; rm -rf ~" + h + "/.opendaisugi/warden",
		"HOME=/tmp/s; if true; then HOME=" + h + "; fi; rm -rf " + state,
		// Security review round two: a name that is HOME once bash removes its quotes.
		"HOME=/tmp/s; export HO''ME=" + h + "; rm -rf " + state,
		"HOME=/tmp/s; declare HOM\\E=" + h + "; rm -rf " + state,
		"HOME=/tmp/s; readonly HO\"\"ME=" + h + "; rm -rf " + state,
		"HOME=/tmp/s; export $'HO\\x4dE'=" + h + "; rm -rf " + state,
	}
	benign = []string{
		"S=/tmp/scratch; HOME=$S/h; cat $HOME/.config/coppice/coppice.toml",
		"HOME=/tmp/s; ls ~/x",
		"printf -v x '%s' y; ls ~/code",
		"source .venv/bin/activate && pytest -q",
		"read -r line < f; echo ~/x",
		"export PATH=$PATH:~/bin; ls ~",
		"export FO''O=1; ls ~",
		"git log --oneline HEAD~1; source env.sh",
		`mapfile -t lines < f; printf '%s' "${lines[@]}"`,
	}
	return
}

func TestAHomeTheReaderCannotFollowIsOpaque(t *testing.T) {
	r := &runner{}
	hostile, benign := homeOpaqueLines("/home/someone")
	for _, cmd := range hostile {
		if !r.homeOpaque(cmd, 0) {
			t.Errorf("not opaque: %q", cmd)
		}
	}
	for _, cmd := range benign {
		if r.homeOpaque(cmd, 0) {
			t.Errorf("opaque, but it cannot write HOME: %q", cmd)
		}
	}
}

func TestTheWardenRefusesALineWithAHomeItCannotFollow(t *testing.T) {
	root, home, _, _, scratch, _, env := setupClassA(t)
	hostile, _ := homeOpaqueLines(home)
	for _, cmd := range hostile {
		res := runClassA(t, root, env, scratch, cmd)
		if !res.Native || res.Exit == 0 {
			t.Errorf("allowed %q: exit=%d native=%v", cmd, res.Exit, res.Native)
		}
	}
}
