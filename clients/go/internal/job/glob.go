package job

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// fnmatch is fnmatch.fnmatchcase(name, pat): `*` is any run of characters
// (a slash too), `?` any one, `[...]` a class with `!` to negate.
func fnmatch(name, pat string) bool {
	return fnmatchRunes([]rune(name), []rune(pat))
}

func fnmatchRunes(name, pat []rune) bool {
	for len(pat) > 0 {
		switch pat[0] {
		case '*':
			for len(pat) > 0 && pat[0] == '*' {
				pat = pat[1:]
			}
			if len(pat) == 0 {
				return true
			}
			for i := 0; i <= len(name); i++ {
				if fnmatchRunes(name[i:], pat) {
					return true
				}
			}
			return false
		case '?':
			if len(name) == 0 {
				return false
			}
			name, pat = name[1:], pat[1:]
		case '[':
			j := 1
			if j < len(pat) && pat[j] == '!' {
				j++
			}
			if j < len(pat) && pat[j] == ']' {
				j++
			}
			for j < len(pat) && pat[j] != ']' {
				j++
			}
			if j >= len(pat) {
				// No closing bracket: the bracket is itself.
				if len(name) == 0 || name[0] != '[' {
					return false
				}
				name, pat = name[1:], pat[1:]
				continue
			}
			if len(name) == 0 || !inClass(name[0], pat[1:j]) {
				return false
			}
			name, pat = name[1:], pat[j+1:]
		default:
			if len(name) == 0 || name[0] != pat[0] {
				return false
			}
			name, pat = name[1:], pat[1:]
		}
	}
	return len(name) == 0
}

func inClass(c rune, stuff []rune) bool {
	negate := false
	if len(stuff) > 0 && stuff[0] == '!' {
		negate, stuff = true, stuff[1:]
	}
	if len(stuff) == 0 {
		// "[!]" is any one character; "[]" cannot be written.
		return negate
	}
	hit := false
	for i := 0; i < len(stuff); i++ {
		if i+2 < len(stuff) && stuff[i+1] == '-' {
			if stuff[i] <= c && c <= stuff[i+2] {
				hit = true
			}
			i += 2
			continue
		}
		if stuff[i] == c {
			hit = true
		}
	}
	return hit != negate
}

func hasMagic(s string) bool { return strings.ContainsAny(s, "*?[") }

// parts is the pattern's components as pathlib joins them to the job
// folder: no empty part, no "." part, no trailing slash.
func parts(pattern string) []string {
	var out []string
	for _, p := range strings.Split(pattern, "/") {
		if p != "" && p != "." {
			out = append(out, p)
		}
	}
	return out
}

// globRel is glob.glob(str(job_dir / pattern)) with each match relative
// to the job folder. A part with no pattern character is taken as it is;
// a pattern part matches the names of its folder, never a name that
// starts with a dot unless the part does.
func globRel(jobDir, pattern string) []string {
	comps := parts(pattern)
	if len(comps) == 0 {
		return []string{""}
	}
	var out []string
	var walk func(rel string, rest []string)
	walk = func(rel string, rest []string) {
		c, last := rest[0], len(rest) == 1
		join := func(name string) string {
			if rel == "" {
				return name
			}
			return rel + "/" + name
		}
		if !hasMagic(c) {
			if !last {
				walk(join(c), rest[1:])
			} else if _, err := os.Lstat(filepath.Join(jobDir, join(c))); err == nil {
				out = append(out, join(c))
			}
			return
		}
		entries, err := os.ReadDir(filepath.Join(jobDir, rel))
		if err != nil {
			return
		}
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") && !strings.HasPrefix(c, ".") {
				continue
			}
			if !fnmatch(name, c) {
				continue
			}
			if last {
				out = append(out, join(name))
			} else {
				walk(join(name), rest[1:])
			}
		}
	}
	walk("", comps)
	return out
}

func isFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// FilesOf is the files a filled-in input or output names, as sorted
// paths relative to the job folder: the file itself, each match of a
// pattern, and every file under a folder.
func FilesOf(jobDir, pattern string) []string {
	found := map[string]bool{}
	for _, rel := range globRel(jobDir, pattern) {
		abs := filepath.Join(jobDir, rel)
		if isDir(abs) {
			_ = filepath.WalkDir(abs, func(p string, d os.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if !d.IsDir() && isFile(p) {
					if r, err := filepath.Rel(jobDir, p); err == nil {
						found[r] = true
					}
				}
				return nil
			})
		} else if isFile(abs) {
			found[rel] = true
		}
	}
	out := make([]string, 0, len(found))
	for f := range found {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}
