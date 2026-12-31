package drive

import (
	"context"
	"time"
)

// Say corrects a running task: pending lines are dropped and the next turn has
// the updated goal. It reports whether a task took the correction.
func (s *Session) Say(text string) bool { return s.interrupt(false, text) }

// Stop ends the task for good.
func (s *Session) Stop() { s.interrupt(true, "") }

// Once interrupt returns, no earlier line can start an action: its epoch is
// dead, and an action already started has returned or is stuck.
func (s *Session) interrupt(stop bool, text string) bool {
	s.mu.Lock()
	s.stopped = s.stopped || stop
	// A second Stop still waits below; a correction after Stop is refused.
	if s.run == nil || s.over || (!stop && s.stopped) {
		s.mu.Unlock()
		return false
	}
	s.cancel()
	refuses := s.open == Confirm || s.decided // "no thanks" is a no as well
	s.open, s.decided = "", false
	if !stop {
		s.refuses = s.refuses || refuses
		s.goal += "\nCorrection from the person: " + text
		s.corrected = true
		s.epoch, s.cancel = context.WithCancel(s.run)
	}
	acting, released := s.inflight, s.release()
	s.mu.Unlock()
	grace := time.After(releaseGrace)
	for _, c := range []<-chan struct{}{released, acting} {
		if c != nil {
			select {
			case <-c:
			case <-grace:
				return true
			}
		}
	}
	return true
}

// Answer replies to the open question with this id. A late reply is ignored.
func (s *Session) Answer(id int, text string) bool { return s.answer(id, Ask, reply{text: text}) }

// Approve says yes or no to the described step with this id.
func (s *Session) Approve(id int, yes bool) bool { return s.answer(id, Confirm, reply{yes: yes}) }

func (s *Session) answer(id int, kind string, r reply) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open != kind || s.asked != id {
		return false
	}
	s.open, s.decided = "", kind == Confirm
	s.reply <- r
	return true
}

// question puts a question to the person. wait then gets the reply.
func (s *Session) question(epoch context.Context, kind, text, line string) <-chan reply {
	ch := make(chan reply, 1)
	s.mu.Lock()
	if epoch.Err() != nil {
		s.mu.Unlock()
		return ch
	}
	s.asked++
	id := s.asked
	s.open, s.reply, s.decided = kind, ch, false
	s.mu.Unlock()
	if s.front != nil {
		s.front.Invite(epoch)
	}
	s.report(Waiting, "")
	s.on(Event{Kind: kind, Text: text, Line: line, ID: id})
	return ch
}

// wait returns the reply. ok is false when none came in time or the epoch died.
func (s *Session) wait(epoch context.Context, ch <-chan reply) (r reply, ok bool) {
	open, end := context.WithCancel(epoch)
	defer end()
	s.after(open, s.opt.AnswerWait, end)
	select {
	case r = <-ch:
		ok = true
	case <-open.Done():
	}
	s.mu.Lock()
	s.open = ""
	s.mu.Unlock()
	return r, ok && epoch.Err() == nil
}
