package dropnote

// Timers is how many of p's timers are armed and have neither fired nor been stopped.
func Timers(p *Period) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.timers
}

// Seq is the number of p's open (or last) period.
func Seq(p *Period) uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seq
}

// Fire runs a timer of period seq as if it had fired: one that fired just as Close stopped it.
func Fire(p *Period, seq uint64) {
	p.mu.Lock()
	p.timers++
	p.mu.Unlock()
	p.fire(seq)
}

// SetBeforeReport makes p's timers run f between taking their report and calling OnClose.
// Call it before the first Note.
func SetBeforeReport(p *Period, f func()) { p.beforeReport = f }
