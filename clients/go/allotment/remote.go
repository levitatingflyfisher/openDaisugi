package allotment

import "fmt"

// guard is the check on a card that peers may claim. It applies to a
// token owner, which is an owner that came over HTTP, and to nobody
// else: the machine's own callers always pass.
//
// A remote claim is refused when the card is not offered, when the
// host's free RAM is under the floor, and when free RAM could not be
// read. The guard protects the machine's owner, so it fails closed.
func (st *stepper) guard(o Owner) *FxRefuse {
	if !o.Remote() {
		return nil
	}
	p := st.s.Policy
	if !p.Offered {
		return &FxRefuse{Code: CodeNotOffered, Message: "this machine does not offer its card to peers."}
	}
	if !st.s.RAMKnown {
		return &FxRefuse{Code: CodeLowRAM, Message: "this machine could not read its free RAM, so it takes no remote claim."}
	}
	if st.s.RAMFreeMB < p.MinRAMFreeMB {
		return &FxRefuse{Code: CodeLowRAM,
			Message: fmt.Sprintf("this machine has %d MiB of RAM free and keeps %d for its owner.", st.s.RAMFreeMB, p.MinRAMFreeMB)}
	}
	return nil
}

// lowRAM reports whether the host's free RAM is known to be under the
// floor. A held remote lease is then asked to yield. When free RAM is
// not known, a lease already held is left alone: only new claims are
// refused.
func (st *stepper) lowRAM() bool {
	return st.s.RAMKnown && st.s.RAMFreeMB < st.s.Policy.MinRAMFreeMB
}
