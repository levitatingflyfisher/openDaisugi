//go:build amd64

package fence

// auditArch is AUDIT_ARCH_X86_64: a call under any other architecture is
// killed.
const auditArch = 0xc000003e

// deniedSyscalls are the x86-64 calls the sandbox refuses with EPERM: the
// ones a pane never needs and an escape often does. ptrace is not here:
// the PID namespace keeps it inside the pane. TIOCSTI is the kernel's
// (dev.tty.legacy_tiocsti).
var deniedSyscalls = []uint32{
	425, 426, 427, // io_uring_setup, io_uring_enter, io_uring_register
	248, 249, 250, // add_key, request_key, keyctl
	321,      // bpf
	298,      // perf_event_open
	323,      // userfaultfd
	246, 320, // kexec_load, kexec_file_load
	175, 313, 176, // init_module, finit_module, delete_module
	304, // open_by_handle_at
}
