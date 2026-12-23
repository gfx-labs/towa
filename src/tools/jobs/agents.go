package jobs

import (
	"context"
	"errors"
	"fmt"

	"github.com/gfx-labs/towa/src/transcript"
)

// Message is text one agent sent another.
type Message struct {
	// From names the sender as the receiver knows it.
	From string
	Text string
	// Asks says the sender waits for a reply.
	Asks bool
}

// question is a subagent waiting for its parent to reply. released says it
// was sent a reply, or that there is none.
type question struct{ released bool }

// Errors of a message that was not sent.
var (
	// ErrNoAgent: no subagent has the id.
	ErrNoAgent = errors.New("jobs: no such subagent")
	// ErrAsking: the subagent already waits for a reply.
	ErrAsking = errors.New("jobs: the subagent already waits for a reply")
)

// NoReply is the sender of the message that ends a wait the parent did not
// answer.
const NoReply = "towa"

// StartAgent runs a subagent as a job of the set. The job's Inbox is the
// subagent's own set, which run gives its session. The job is cancelled with
// ctx, so a caller that does not wait for it detaches ctx first.
func (s *Set) StartAgent(ctx context.Context, callID, label string, run func(ctx context.Context, j *Job) (transcript.Outcome, string)) (*Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	s.agents++
	runCtx, cancel := context.WithCancel(ctx)
	j := &Job{
		ID: fmt.Sprintf("agent%d", s.agents), CallID: callID, Label: label, Inbox: NewSet(),
		cancel: cancel, done: make(chan struct{}),
	}
	s.list = append(s.list, j)
	go func() {
		defer cancel()
		j.outcome, j.report = run(runCtx, j)
		close(j.done)
		s.wake()
	}()
	return j, nil
}

// Agents returns the ids of the subagents that run, in the order they
// started.
func (s *Set) Agents() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for _, j := range s.list {
		if j.Inbox != nil && !ended(j) {
			ids = append(ids, j.ID)
		}
	}
	return ids
}

// Post gives the set's session a message, which its model reads with its
// next request. It returns ErrClosed when the session has ended.
func (s *Set) Post(m Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.post(m)
}

func (s *Set) post(m Message) error {
	if s.closed {
		return ErrClosed
	}
	s.messages = append(s.messages, m)
	s.wake()
	return nil
}

// Tell posts a message to the subagent id of this set.
func (s *Set) Tell(id string, m Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.list {
		if j.Inbox != nil && j.ID == id {
			if err := j.Inbox.Post(m); err != nil {
				return err
			}
			if j.asking != nil {
				j.asking.released = true
			}
			return nil
		}
	}
	return ErrNoAgent
}

// Ask posts m from the subagent j to s, the set j is in, and waits for a
// message to j. When the model of s ends its response without replying, the
// message is one from NoReply: otherwise each would wait for the other.
func (s *Set) Ask(ctx context.Context, j *Job, m Message) ([]Message, error) {
	q := &question{}
	m.Asks = true
	s.mu.Lock()
	if j.asking != nil {
		s.mu.Unlock()
		return nil, ErrAsking
	}
	if err := s.post(m); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	j.asking = q
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		j.asking = nil
		s.mu.Unlock()
	}()
	for {
		if got := j.Inbox.TakeMessages(); len(got) > 0 {
			return got, nil
		}
		select {
		case <-j.Inbox.ended:
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		}
	}
}

// TakeMessages returns the messages that were not read, in the order they
// came, and removes them.
func (s *Set) TakeMessages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.messages
	s.messages = nil
	return out
}

// releaseAsking ends the wait of every subagent whose question was read and
// not answered. s.mu must be held, with no message waiting in s.
func (s *Set) releaseAsking() {
	for _, j := range s.list {
		if j.asking == nil || j.asking.released {
			continue
		}
		j.asking.released = true
		// A closed inbox is a subagent that is ending, which waits for nothing.
		_ = j.Inbox.Post(Message{From: NoReply, Text: "Your parent read your message and ended its response without a reply. Go on without one."})
	}
}
