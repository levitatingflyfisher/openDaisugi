package willow

import "testing"

// The same pairs as tests/test_room_invite_secrets.py.
func TestAURLLosesItsSecrets(t *testing.T) {
	for _, c := range [][2]string{
		{"https://u:CANARY@h.example/r.git", "https://h.example/r.git"},
		{"HTTPS://CANARY@h.example:8/r?x=a@b", "HTTPS://h.example:8/r?x=a@b"},
		{"http://u:CAN@ARY@h/r", "http://h/r"},
		{"https://u:CAN ARY@h/r", "https://h/r"},
		{"ssh://git:CANARY@h/r.git", "ssh://git@h/r.git"},
		{"ssh://git@h:22/r.git", "ssh://git@h:22/r.git"},
		{"git@h.example:org/r.git", "git@h.example:org/r.git"},
		{"alice@box:/srv/rooms", "alice@box:/srv/rooms"},
		{"/srv/a@b/r.git", "/srv/a@b/r.git"},
		{"https://h.example/@team/r", "https://h.example/@team/r"},
		{"fatal: 'https://u:CANARY@h/r' and ftp://u:CANARY@k/x failed", "fatal: 'https://h/r' and ftp://u@k/x failed"},
	} {
		if got := hideURLSecrets(c[0]); got != c[1] {
			t.Errorf("%q: got %q, want %q", c[0], got, c[1])
		}
		for _, err := range []error{roomErr("%s", c[0]), roomErrCoded("x", "", "%s", c[0])} {
			if err.Error() != c[1] {
				t.Errorf("error for %q: got %q", c[0], err)
			}
		}
	}
}
