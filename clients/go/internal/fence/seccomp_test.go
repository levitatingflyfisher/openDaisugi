package fence

import (
	"encoding/binary"
	"os/exec"
	"strings"
	"testing"
)

// The sandbox's seccomp filter (phase 2 of the pane sandbox plan): the
// calls a pane never needs and an escape often does are refused with
// EPERM; every other call is allowed; a call made under another
// architecture or the x32 numbering is refused too.

// runBPF is a classic BPF interpreter for the instructions the filter
// uses, over a seccomp_data of (nr, arch).
func runBPF(t *testing.T, prog []byte, nr, arch uint32) uint32 {
	t.Helper()
	if len(prog)%8 != 0 {
		t.Fatalf("program length %d", len(prog))
	}
	var data [64]byte
	binary.LittleEndian.PutUint32(data[0:], nr)
	binary.LittleEndian.PutUint32(data[4:], arch)
	var acc uint32
	for pc := 0; pc < len(prog)/8; {
		ins := prog[pc*8:]
		code := binary.LittleEndian.Uint16(ins[0:])
		jt, jf := int(ins[2]), int(ins[3])
		k := binary.LittleEndian.Uint32(ins[4:])
		switch code {
		case 0x20: // ld w abs
			acc = binary.LittleEndian.Uint32(data[k:])
			pc++
		case 0x15: // jeq k
			if acc == k {
				pc += 1 + jt
			} else {
				pc += 1 + jf
			}
		case 0x35: // jge k
			if acc >= k {
				pc += 1 + jt
			} else {
				pc += 1 + jf
			}
		case 0x06: // ret k
			return k
		default:
			t.Fatalf("instruction %#x at %d", code, pc)
		}
	}
	t.Fatal("fell off the end")
	return 0
}

const (
	retAllow   = 0x7fff0000
	retKill    = 0x80000000
	retErrPerm = 0x00050000 | 1
)

func TestTheSeccompFilterRefusesOnlyItsList(t *testing.T) {
	prog, err := SeccompProgram()
	if err != nil {
		t.Skip(err)
	}
	for _, nr := range DeniedSyscalls() {
		if got := runBPF(t, prog, nr, auditArch); got != retErrPerm {
			t.Errorf("syscall %d: %#x, want EPERM", nr, got)
		}
	}
	for _, nr := range []uint32{0, 1, 2, 59, 60, 231, 444, 445, 446} { // read write open execve exit exit_group landlock_*
		if got := runBPF(t, prog, nr, auditArch); got != retAllow {
			t.Errorf("syscall %d: %#x, want allow", nr, got)
		}
	}
	if got := runBPF(t, prog, 0x40000000|0, auditArch); got != retErrPerm {
		t.Errorf("an x32 call: %#x, want EPERM", got)
	}
	if got := runBPF(t, prog, 0, 0x40000003); got != retKill { // i386
		t.Errorf("another architecture: %#x, want kill", got)
	}
}

// On this box, inside a real sandbox: io_uring_setup(1, NULL), which
// fails with EFAULT outside, is refused with EPERM; an ordinary call still
// works.
func TestADeniedCallIsRefusedInsideTheSandbox(t *testing.T) {
	d := boxDaisugi(t)
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3 to make the call")
	}
	h := newBoxHome(t)
	script := `/usr/bin/python3 -c 'import ctypes,os; l=ctypes.CDLL(None,use_errno=True); r=l.syscall(425,1,0); print("io_uring", r, ctypes.get_errno()); print("pid", os.getpid() > 0)'`
	out, err := h.cmd(d, script).CombinedOutput()
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "io_uring -1 1") || !strings.Contains(string(out), "pid True") {
		t.Fatalf("%s", out)
	}
}
