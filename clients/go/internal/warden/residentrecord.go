package warden

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"strconv"
	"syscall"
)

// ResidentRecordName is warden_client.RECORD_NAME: the record the resident
// warden writes beside its socket when it starts, its pid and the
// executable it runs. A hook asks the socket only when the peer of the
// connection is that process. The record is warden state, which
// only the operator writes.
const ResidentRecordName = "resident.json"

const residentRecordMax = 4096

// WriteResidentRecord is warden_client.write_record: this process's pid
// and executable, 0600, replaced whole.
func WriteResidentRecord(root string) error {
	exe, err := os.Readlink("/proc/self/exe")
	if err != nil {
		return err
	}
	body, err := json.Marshal(struct {
		Pid int    `json:"pid"`
		Exe string `json:"exe"`
	}{os.Getpid(), exe})
	if err != nil {
		return err
	}
	path := root + "/" + ResidentRecordName
	tmp := root + "/." + ResidentRecordName + "." + strconv.Itoa(os.Getpid())
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(append(body, '\n'))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(tmp)
		return werr
	}
	return os.Rename(tmp, path)
}

// RemoveResidentRecord is warden_client.remove_record: the record goes
// only while it still names this process.
func RemoveResidentRecord(root string) {
	if pid, _, ok := readResidentRecord(root); ok && pid == os.Getpid() {
		os.Remove(root + "/" + ResidentRecordName)
	}
}

// readResidentRecord is warden_client.read_record: the recorded pid and
// executable, or false when there is no record to trust: missing, not a
// regular file of this user, open to others, or not the right shape.
func readResidentRecord(root string) (int, string, bool) {
	path := root + "/" + ResidentRecordName
	var st syscall.Stat_t
	if syscall.Lstat(path, &st) != nil {
		return 0, "", false
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG || int(st.Uid) != os.Getuid() || st.Mode&0o077 != 0 {
		return 0, "", false
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, "", false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, residentRecordMax))
	if err != nil {
		return 0, "", false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if dec.Decode(&doc) != nil {
		return 0, "", false
	}
	num, ok := doc["pid"].(json.Number)
	if !ok {
		return 0, "", false
	}
	pid, err := strconv.Atoi(num.String())
	if err != nil || pid <= 0 {
		return 0, "", false
	}
	exe, ok := doc["exe"].(string)
	if !ok || exe == "" {
		return 0, "", false
	}
	return pid, exe, true
}

// PeerIsRecorded is warden_client.peer_is_recorded: true when the process
// at the other end of c is the recorded resident warden. Any failure is
// false, so the caller falls back to its own deny.
func PeerIsRecorded(c net.Conn, root string) bool {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return false
	}
	pid, exe, ok := readResidentRecord(root)
	if !ok {
		return false
	}
	cred, ok := peerCred(uc)
	if !ok || int(cred.Uid) != os.Getuid() {
		return false
	}
	if cred.Pid == 0 {
		// The peer is outside this process's pid namespace (the fence's
		// sandbox): the kernel shows no pid. No process inside the sandbox
		// can be such a peer, and the sandbox cannot start one outside, so
		// the record and the uid decide.
		return true
	}
	if int(cred.Pid) != pid {
		return false
	}
	got, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
	if err != nil {
		// Inside the fence the kernel does not let the hook read another
		// process's executable (Landlock's ptrace scope). There the pid and
		// the uid decide; any other error is a mismatch.
		return errors.Is(err, fs.ErrPermission)
	}
	return got == exe
}
