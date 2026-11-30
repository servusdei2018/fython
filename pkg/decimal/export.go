package decimal

// Apply rounds exact value to context.
func Apply(exact Decimal, ctx *Context) (Decimal, SignalSet) {
	return applyContext(exact, ctx)
}

// ApplyForTest is an alias kept for external callers.
func ApplyForTest(exact Decimal, ctx *Context) (Decimal, SignalSet) {
	return applyContext(exact, ctx)
}

// ShouldTrap reports whether any signal in set is trapped.
func (c *Context) ShouldTrap(sigs SignalSet) (Signal, bool) {
	return c.shouldTrap(sigs)
}
