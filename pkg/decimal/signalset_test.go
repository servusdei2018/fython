package decimal

import "testing"

func TestSignalSetBitmask(t *testing.T) {
	s := newSignalSet(SigInexact, SigRounded)
	if !s.Has(SigInexact) || !s.Has(SigRounded) {
		t.Fatalf("newSignalSet missing bits: %b", s)
	}
	if s.Has(SigOverflow) || s.Has(SigClamped) {
		t.Fatalf("newSignalSet set unexpected bits: %b", s)
	}

	var order []Signal
	newSignalSet(SigRounded, SigInvalidOperation, SigClamped).Each(func(sig Signal) {
		order = append(order, sig)
	})
	want := []Signal{SigClamped, SigRounded, SigInvalidOperation}
	if len(order) != len(want) {
		t.Fatalf("Each visited %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("Each visited %v, want %v", order, want)
		}
	}

	if (SigInexact.Mask()).Has(SigRounded) {
		t.Fatalf("Mask should be a single signal")
	}
	if newSignalSet() != 0 {
		t.Fatalf("empty set should be zero")
	}
}

func TestSignalSetZeroAlloc(t *testing.T) {
	if n := testing.AllocsPerRun(1000, func() {
		s := newSignalSet(SigInexact, SigRounded, SigOverflow)
		_ = s.Has(SigInexact)
		_ = s | SigClamped.Mask()
		_ = s &^ SigRounded.Mask()
	}); n != 0 {
		t.Fatalf("SignalSet ops allocated %v times, want 0", n)
	}
}

func TestShouldTrapPrecedence(t *testing.T) {
	ctx := DefaultContext()
	// InvalidOperation outranks DivisionByZero in the precedence order.
	sigs := SigDivisionByZero.Mask() | SigInvalidOperation.Mask()
	sig, ok := ctx.ShouldTrap(sigs)
	if !ok || sig != SigInvalidOperation {
		t.Fatalf("ShouldTrap = (%v,%v), want InvalidOperation", sig, ok)
	}
	// Inexact is not trapped by default.
	if _, ok := ctx.ShouldTrap(SigInexact.Mask()); ok {
		t.Fatalf("Inexact should not trap by default")
	}
}

func TestContextCopyIsValue(t *testing.T) {
	c := DefaultContext()
	c.Flags = SigInexact.Mask()
	cpy := c.Copy()
	cpy.Flags |= SigOverflow.Mask()
	if c.Flags.Has(SigOverflow) {
		t.Fatalf("Copy mutated original flags: %b", c.Flags)
	}
	if !cpy.Flags.Has(SigInexact) {
		t.Fatalf("Copy lost flags: %b", cpy.Flags)
	}
}
