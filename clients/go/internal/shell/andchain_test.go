package shell

import "testing"

// The same lines as tests/test_warden_cd_o28.py.
func TestTheReaderSaysWhenALineIsOneAndChain(t *testing.T) {
	for _, line := range []string{"ls", "cd a && ls", "cd a && cd b && rg x ."} {
		if !ReadLine(line).AndChain {
			t.Errorf("%q: not read as a chain", line)
		}
	}
	for _, line := range []string{
		"cd a; ls", "cd a || ls", "cd a && ls | wc", "cd a && echo $(pwd)", "(cd a) && ls",
		"cd a && { ls; }", "for d in a; do cd $d; done && ls", "X=1 && ls", "cd a && ls # note", "cd a && ls;",
	} {
		if ReadLine(line).AndChain {
			t.Errorf("%q: read as a chain", line)
		}
	}
}
