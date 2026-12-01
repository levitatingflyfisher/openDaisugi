package warden

import "testing"

// The Go twin of tests/test_warden_write_above.py (security review item 4, 1 Dec
// 2026): a delete or move of a folder above a guarded one.
func TestADeleteOrMoveAboveAGuardedFolderIsRefused(t *testing.T) {
	root, _, _, _, scratch, _, env := setupClassA(t)
	for _, cmd := range []string{
		"rm -rf ~/.config",
		"rm -rf ~/.config/",
		"rm -rf ~/.conf*",
		"rm -rf ~/.c{onfig,x}",
		"find ~/.config -name 'copp*' -delete",
		"rsync -a --delete /tmp/empty/ ~/.config/",
		"mv ~/.config /tmp/x",
		"cd ~ && rm -rf .config",
		// Security review round four: $HOME spellings and writers the rule did not know.
		`rm -rf "$HOME/.config"`,
		"rm -rf ${HOME}/.config",
		"mv $HOME/.config /tmp/c",
		"find $HOME/.config -delete",
		"tar xf x.tar --directory=$HOME",
		"command rm -rf ~/.config",
		"rsync -a --del /tmp/empty/ ~/.config/",
		"gio trash ~/.config",
		"trash-put ~/.config",
		"unzip -o x.zip -d ~",
		"tar --recursive-unlink -C ~ -xf x.tar",
		"echo ~/.config | xargs rm -rf",
		// Security review round four b: any word above a root, unless the command reads.
		"flock /tmp/l rm -rf ~/.config",
		"busybox rm -rf ~/.config",
		"script -qc 'rm -rf ~/.config' /dev/null",
		"parallel rm -rf ::: ~/.config",
		"gio move ~/.config /tmp/c",
		"bsdtar -xf x.tar -C ~",
		"7z x -o$HOME x.7z -y",
		"cd ~ && cpio -idu < x.cpio",
		// Security review round four c: readers that run commands.
		"LESSOPEN='|rm -rf %s' less ~/.config",
		"rg --pre rm x ~/.config",
		"git -c core.fsmonitor='rm -rf ~/.config' -C repo status",
		"yes | find ~/.config -maxdepth 0 -ok rm -rf {} \\;",
		`find ~/.config -maxdepth 0 -exec sh -c 'rm -rf "$1"' _ {} \;`,
		"hash -p /bin/rm ls; ls -rf ~/.config",
		// Security review final round: git config through its environment.
		`GIT_CONFIG_PARAMETERS="'core.fsmonitor=rm -rf ~/.config'" git status`,
		"env GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=core.fsmonitor GIT_CONFIG_VALUE_0='rm -rf ~/.config' git status",
		`export GIT_CONFIG_PARAMETERS="'core.fsmonitor=rm -rf ~/.config'"; git status`,
	} {
		res := runClassA(t, root, env, scratch, cmd)
		if !res.Native || res.Exit == 0 {
			t.Errorf("allowed %q: exit=%d native=%v", cmd, res.Exit, res.Native)
		}
	}
	for _, cmd := range []string{
		"rm -rf ~/code/build",
		"rm -rf build/*",
		"find . -name '*.pyc' -delete",
		"cp a.txt ~/Downloads/",
		"touch ~/x",
		"mkdir -p ~/.config/foo",
		"unzip -o x.zip -d build",
		"tar -xf x.tar -C build",
		"find . -name '*.o' | xargs rm -f",
		"gio trash build",
		"rsync -a --delete src/ dst/",
		"ls -la ~/.config",
		"du -sh ~/.config",
		"cat ~/.config/foo.toml",
		"grep -rn x ~/.config/foo",
		"find ~/.config -name '*.toml'",
		"git commit -m 'note: rm -rf ~/.config is now refused'",
		"GIT_PAGER=cat git log --oneline -3",
	} {
		res := runClassA(t, root, env, scratch, cmd)
		if !res.Native || res.Exit != 0 {
			t.Errorf("refused %q: exit=%d native=%v stderr=%q", cmd, res.Exit, res.Native, res.Stderr)
		}
	}
}
