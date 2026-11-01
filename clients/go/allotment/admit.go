package allotment

import "fmt"

// rule is the share and the ceiling of an owner: its own entry, then
// the entry of its kind, then share one and ceiling lead. A token owner
// is never above the remote ceiling, whatever its entry says.
func (p Policy) rule(o Owner) (share float64, ceiling Band) {
	share, ceiling = 1, Lead
	shareSet, ceilingSet := false, false
	for _, key := range []string{string(o), o.Kind()} {
		r, ok := p.Owners[key]
		if !ok {
			continue
		}
		if !shareSet && r.Share > 0 {
			share, shareSet = r.Share, true
		}
		if !ceilingSet && r.HasCeiling {
			ceiling, ceilingSet = r.Ceiling, true
		}
	}
	if o.Remote() && ceiling > p.RemoteCeiling {
		ceiling = p.RemoteCeiling
	}
	return share, ceiling
}

// admit checks a claim and lowers it to what its owner may have. It
// lowers and never raises: the band to the ceiling, the estimate to the
// cap. A lowered claim is a note, not a refusal, so a caller need not
// know the bands to be served.
func admit(p Policy, c Claim) (Claim, []string, *FxRefuse) {
	bad := func(format string, args ...any) (Claim, []string, *FxRefuse) {
		return c, nil, &FxRefuse{Code: CodeBadClaim, Message: fmt.Sprintf(format, args...)}
	}
	if !c.Owner.Valid() {
		return bad("%q is not an owner.", string(c.Owner))
	}
	if c.VRAMMB < 0 || c.EstimateS < 0 || c.DueIn < 0 {
		return bad("vram_mb, estimate_s and due_in_s cannot be negative.")
	}
	switch c.Yield {
	case "":
		c.Yield = YieldInterruptible
	case YieldInterruptible, YieldHold:
	case YieldServe:
		if !httpURL(c.Serves) {
			return bad("a serving claim must name the http URL it serves, not %q.", c.Serves)
		}
		// A server has no planned end: only a higher band ends its lease.
		c.EstimateS = 0
	default:
		return bad("%q is not a yield. Use interruptible, hold or serve.", string(c.Yield))
	}
	if c.Yield != YieldServe && c.Serves != "" {
		return bad("only a serving claim (yield serve) names the endpoint it serves.")
	}
	if c.Band != BandUnset {
		if _, ok := bandNames[c.Band]; !ok {
			return bad("band %d is not a band.", int(c.Band))
		}
	}

	// A claim from another machine moves its work here. This machine's
	// class must be inside the job's reach (ADR-0032). A claim of this
	// machine's own is on its own card, inside any reach.
	if c.Owner.Remote() && p.Place > c.Reach.orDefault() {
		return c, nil, &FxRefuse{Code: CodeNotOffered, Message: fmt.Sprintf(
			"this machine is a %s place and the job's reach is %s: it may not run here.", p.Place, c.Reach.orDefault())}
	}

	var notes []string
	_, ceiling := p.rule(c.Owner)
	if c.Operator && c.Owner.Kind() == KindLocal {
		ceiling = Interactive
	}
	switch {
	case c.Band == BandUnset:
		// It asked for nothing, so it gets lead or its ceiling with no note.
		c.Band = min(Lead, ceiling)
	case c.Band > ceiling:
		c.Band = ceiling
		notes = append(notes, "band lowered to "+ceiling.String())
	}

	if limit := int(p.MaxDeclaredHold.Seconds()); c.EstimateS > limit {
		c.EstimateS = limit
		notes = append(notes, fmt.Sprintf("estimate lowered to %d", limit))
	}
	if c.Yield == YieldHold && c.EstimateS == 0 {
		c.EstimateS = int(p.MaxHold.Seconds())
	}
	return c, notes, nil
}
