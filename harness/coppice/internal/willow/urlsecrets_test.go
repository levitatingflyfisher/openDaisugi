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

// The same lists as tests/test_room_invite_secrets.py.
func TestAnAddressThatCouldHideASecretIsRefused(t *testing.T) {
	for _, c := range [][2]string{
		{"git", "https://u:CAN/ARY@host/r.git"},
		{"git", "ssh://u:CAN/ARY@host/r"},
		{"git", "https://host/r.git?access_token=CANARY"},
		{"http", "http://host:1/?token=CANARY"},
		{"http", "http://u:CAN/ARY@host:1"},
		{"http", "http://u:CAN#ARY@host:1"},
		{"git", "https://u:CAN?ARY@host/r.git"},
		{"git", "https://u:12/CANARY@host/r.git"},
		{"git", "https://CANARY/x@host/r.git"},
		{"git", "https://u:CAN@ARY@host/r.git"},
		{"git", "https://host:CANARY/r.git"},
		{"git", "x y://u:CANARY@host/r.git"},
		{"git", "u:CANARY@host:org/r.git"},
		{"ssh", "u:CANARY@host:/srv"},
		{"http", "http://u:x[CANARY@host"},
		{"http", "http://u:CAN\u2100ARY@host"},
	} {
		if _, err := ValidateRemoteConfig(c[0], c[1], "", ""); err == nil || err.Error() != badAddress {
			t.Errorf("%s %q: got %v", c[0], c[1], err)
		}
		if uri, err := BuildInviteURI("r", c[0], c[1], "", ""); err == nil {
			t.Errorf("%s %q made an invite: %s", c[0], c[1], uri)
		}
	}
	for _, c := range [][2]string{
		{"git", "https://u:p%2F%40@host:8443/org/r.git"},
		{"git", "ssh://git@host:22/r.git"},
		{"git", "https://[fd7a::1]:8/r.git"},
		{"git", "file:///srv/a@b/r.git"},
		{"git", "git@h.example:org/r.git"},
		{"git", "/srv/none/a:b@c/r.git"},
		{"ssh", "alice@box:/srv/a@b"},
		{"http", "http://127.0.0.1:8097/rooms"},
	} {
		if cfg, err := ValidateRemoteConfig(c[0], c[1], "", ""); err != nil || cfg.Target != c[1] {
			t.Errorf("%s %q: got %q, %v", c[0], c[1], cfg.Target, err)
		}
	}
}
