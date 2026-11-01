//go:build !amd64

package fence

const auditArch = 0

var deniedSyscalls []uint32
