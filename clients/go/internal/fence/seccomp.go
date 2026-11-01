package fence

import (
	"encoding/binary"
	"errors"
)

// The sandbox's seccomp filter (phase 2 of the pane sandbox plan), a
// classic BPF program bwrap loads with --seccomp. It allows every call but
// the deniedSyscalls, which get EPERM; a call in the x32 numbering gets
// EPERM too (the classic way around a list); a call under another
// architecture kills the process.

const (
	seccompRetKill  = 0x80000000 // SECCOMP_RET_KILL_PROCESS
	seccompRetAllow = 0x7fff0000 // SECCOMP_RET_ALLOW
	seccompRetEPERM = 0x00050000 | 1
	x32Bit          = 0x40000000
)

type bpfIns struct {
	code   uint16
	jt, jf uint8
	k      uint32
}

// DeniedSyscalls is the list the filter refuses.
func DeniedSyscalls() []uint32 { return append([]uint32(nil), deniedSyscalls...) }

// SeccompProgram is the filter as bwrap reads it: struct sock_filter
// entries, little-endian. An architecture with no list is an error, so a
// sandbox there does not start without its filter.
func SeccompProgram() ([]byte, error) {
	if auditArch == 0 || len(deniedSyscalls) == 0 {
		return nil, errors.New("the sandbox's seccomp filter exists for x86-64 only")
	}
	const (
		ldAbs = 0x20
		jeq   = 0x15
		jge   = 0x35
		ret   = 0x06
	)
	ins := []bpfIns{
		{ldAbs, 0, 0, 4}, // arch
		{jeq, 1, 0, auditArch},
		{ret, 0, 0, seccompRetKill},
		{ldAbs, 0, 0, 0}, // nr
	}
	// Every jump to the EPERM return is filled in once its index is known.
	var toDeny []int
	toDeny = append(toDeny, len(ins))
	ins = append(ins, bpfIns{jge, 0, 0, x32Bit})
	for _, nr := range deniedSyscalls {
		toDeny = append(toDeny, len(ins))
		ins = append(ins, bpfIns{jeq, 0, 0, nr})
	}
	ins = append(ins, bpfIns{ret, 0, 0, seccompRetAllow})
	deny := len(ins)
	ins = append(ins, bpfIns{ret, 0, 0, seccompRetEPERM})
	for _, at := range toDeny {
		ins[at].jt = uint8(deny - at - 1)
	}
	out := make([]byte, 8*len(ins))
	for i, x := range ins {
		binary.LittleEndian.PutUint16(out[i*8:], x.code)
		out[i*8+2], out[i*8+3] = x.jt, x.jf
		binary.LittleEndian.PutUint32(out[i*8+4:], x.k)
	}
	return out, nil
}
