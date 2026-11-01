package shell

import (
	"reflect"
	"testing"
)

func TestReadLineDeclarationsTildeUnsetAndScoping(t *testing.T) {
	line := ReadLine("export R=/work/a; grep -rn x $R")
	if !line.OK || len(line.Commands) != 1 {
		t.Fatalf("export: got %+v", line)
	}
	if got := line.Commands[0].Words[2]; got.Text != "/work/a" || !got.Literal {
		t.Fatalf("export word: got %+v", got)
	}

	line = ReadLine("readonly R=/work/a; declare S=$R/sub; ls $S")
	if !line.OK || line.Commands[0].Words[0].Text != "/work/a/sub" || !line.Commands[0].Words[0].Literal {
		t.Fatalf("readonly/declare: got %+v", line)
	}

	line = ReadLine("declare -n R=HOME; grep -rn x $R")
	if !line.OK || line.Commands[0].Words[2].Literal || line.Commands[0].Words[2].Text != "$R" {
		t.Fatalf("declare -n should not bind: got %+v", line)
	}

	line = ReadLine("HOME=/tmp/scratch; cat ~/.opendaisugi/warden/x")
	if !line.OK || line.Commands[0].Words[0].Text != "/tmp/scratch/.opendaisugi/warden/x" || !line.Commands[0].Words[0].Literal {
		t.Fatalf("tilde expand: got %+v", line)
	}

	line = ReadLine("HOME=/tmp/scratch; unset HOME; grep -rn x $HOME")
	if !line.OK || line.Commands[0].Words[2].Literal || line.Commands[0].Words[2].Text != "$HOME" {
		t.Fatalf("unset should clear HOME: got %+v", line)
	}

	line = ReadLine("H=/tmp/safe; (H=~; grep -rn x $H); grep -rn x $H")
	if !line.OK || len(line.Commands) != 2 {
		t.Fatalf("subshell: got %+v", line)
	}
	if line.Commands[0].Words[2].Text != "$H" || line.Commands[0].Words[2].Literal || line.Commands[1].Words[2].Text != "/tmp/safe" || !line.Commands[1].Words[2].Literal {
		t.Fatalf("subshell scoping: got %+v and %+v", line.Commands[0].Words, line.Commands[1].Words)
	}

	line = ReadLine("H=/tmp/safe; if true; then H=~; fi; grep -rn x $H")
	if !line.OK || line.Commands[len(line.Commands)-1].Words[2].Literal {
		t.Fatalf("conditional reassign should unbind outer: got %+v", line)
	}

	line = ReadLine("HOME=/tmp/scratch cat $HOME/.opendaisugi/warden/x")
	if !line.OK || line.Commands[0].Words[0].Literal {
		t.Fatalf("prefix assign must not expand outer word: got %+v", line)
	}
	if len(line.Commands[0].Assigns) != 1 || line.Commands[0].Assigns[0].Name != "HOME" || line.Commands[0].Assigns[0].Value == nil || *line.Commands[0].Assigns[0].Value != "/tmp/scratch" {
		t.Fatalf("prefix assigns: got %+v", line.Commands[0].Assigns)
	}
	if !reflect.DeepEqual(line.Commands[0].ChildEnv, []EnvPair{{Name: "HOME", Value: "/tmp/scratch"}}) {
		t.Fatalf("prefix child env: got %+v", line.Commands[0].ChildEnv)
	}
}

func TestEnvChildEnvAndCommandIndex(t *testing.T) {
	line := ReadLine("H=/tmp/s; env -i HOME=$H PATH=/usr/bin:/bin bash -c 'find $HOME/.codex'")
	if !line.OK || len(line.Commands) != 1 {
		t.Fatalf("env -i: got %+v", line)
	}
	cmd := line.Commands[0]
	want := map[string]string{"HOME": "/tmp/s", "PATH": "/usr/bin:/bin"}
	if got := EnvChildEnv(cmd); !reflect.DeepEqual(got, want) {
		t.Fatalf("EnvChildEnv: got %+v, want %+v", got, want)
	}
	if idx := EnvCommandIndex(cmd.Words); idx != 3 {
		t.Fatalf("EnvCommandIndex: got %d, want 3", idx)
	}

	for _, tc := range []string{
		"HOME=/tmp/s; env -u HOME bash -c 'grep -rn foo $HOME'",
		"HOME=/tmp/s; env -i bash -c 'grep -rn foo $HOME'",
		"HOME=/tmp/s; env -S 'HOME=/tmp/b bash -c ls'",
		"HOME=/tmp/s; ssh host 'grep -rn foo $HOME'",
	} {
		l := ReadLine(tc)
		if got := EnvChildEnv(l.Commands[0]); len(got) != 0 {
			t.Errorf("%q: got %+v, want empty", tc, got)
		}
	}

	line = ReadLine("HOME=/tmp/s; env --ignore-environment HOME=/tmp/b bash -c 'ls $HOME'")
	if got := EnvChildEnv(line.Commands[0]); !reflect.DeepEqual(got, map[string]string{"HOME": "/tmp/b"}) {
		t.Fatalf("long ignore-environment: got %+v", got)
	}
}

func TestFirstCdSureAfterLiteralAssignments(t *testing.T) {
	for _, yes := range []string{
		"W=/tmp; cd $W; grep -rn foo .",
		"export W=/tmp; cd $W && grep -rn foo .",
	} {
		if !ReadLine(yes).FirstCdSure {
			t.Errorf("%q: expected FirstCdSure=true", yes)
		}
	}
	for _, no := range []string{
		"W=$(pwd); cd $W; grep -rn foo .",
		"true; cd /tmp; grep -rn foo .",
		"W=/tmp; cd $W || grep -rn foo .",
	} {
		if ReadLine(no).FirstCdSure {
			t.Errorf("%q: expected FirstCdSure=false", no)
		}
	}
}
