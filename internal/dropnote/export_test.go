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

// FireLater stops p's armed timer as if it had just fired and returns that fire, to run later:
// a timer that fired as Recheck ran, waiting for the lock. The timer stays counted until it runs.
func FireLater(p *Period) func() {
	p.mu.Lock()
	seq := p.seq
	p.timer.Stop()
	p.mu.Unlock()
	return func() { p.fire(seq) }
}

// SetBeforeReport makes p's timers run f between taking their report and calling OnClose.
// Call it before the first Note.
func SetBeforeReport(p *Period, f func()) { p.beforeReport = f }
