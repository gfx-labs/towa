package loop

import (
	"sync"
	"time"

	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/transcript"
)

// Progress is what the turns that answer one prompt have used together. A
// turn ends when the model does, though its background work may go on. The
// turn that takes up what the work reports is given the Progress of the one
// before, so that the limits hold for the prompt and not for each turn. The
// zero value is that of a prompt nothing was used for.
type Progress struct {
	// started is when the first turn began, by the loop's clock. deadline
	// is when limits.max_wall ends the answer, and zero without that limit.
	started, deadline time.Time
	// final is the text of the last response.
	final string
	// stopDenials is how often a stop hook kept the model going.
	stopDenials int64

	// mu guards spent: a tool may add to it while others run, and a
	// background subagent after its turn has ended.
	mu    sync.Mutex
	spent Spent
}

// begin records the start of the answer. A turn that follows changes nothing.
func (p *Progress) begin(now time.Time, limits config.Limits) {
	if !p.started.IsZero() {
		return
	}
	p.started = now
	if limits.MaxWall > 0 {
		p.deadline = time.Now().Add(limits.MaxWall)
	}
}

// Deadline is when limits.max_wall ends the answer. It reports false
// without that limit.
func (p *Progress) Deadline() (time.Time, bool) { return p.deadline, !p.deadline.IsZero() }

func (p *Progress) add(u transcript.Usage) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.spent.Add(u)
}

func (p *Progress) ran(calls int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.spent.ToolCalls += calls
}

func (p *Progress) clock(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.spent.Wall = now.Sub(p.started)
}

func (p *Progress) snapshot() Spent {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.spent
}
