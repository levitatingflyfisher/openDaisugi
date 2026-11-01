package server

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

// meminfoPath is where Linux says how much RAM is free. A system with
// no such file has no answer, and the allotment guard then takes no
// remote claim.
const meminfoPath = "/proc/meminfo"

// ramFreeMB reads MemAvailable from a meminfo file, in MiB. It answers
// false when the file is missing or does not say: the guard on an
// offered card fails closed, so "not known" must never read as a number.
func ramFreeMB(path string) (int, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		rest, ok := strings.CutPrefix(sc.Text(), "MemAvailable:")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) != 2 || fields[1] != "kB" {
			return 0, false
		}
		kb, err := strconv.Atoi(fields[0])
		if err != nil || kb < 0 {
			return 0, false
		}
		return kb / 1024, true
	}
	return 0, false
}
