package main

import "fmt"

// Notifier shows a notification outside the window: a Windows toast.
// The companion's says only that friends wait, never who or for what,
// and leaves it out while the window is in front.
type Notifier interface {
	Notify(title, body string) error
}

// newRequestsLocked marks pending as announced and says whether any of
// them weren't before, this run: each request is announced once, however
// often the guest list repeats it.
func (s *PotatoService) newRequestsLocked(pending []string) bool {
	if s.hostAsked == nil {
		s.hostAsked = map[string]bool{}
	}
	fresh := false
	for _, id := range pending {
		if !s.hostAsked[id] {
			s.hostAsked[id] = true
			fresh = true
		}
	}
	return fresh
}

// notifyWaiting tells the user that waiting friends ask to join run's
// share. A failure is logged once a run, without its error, which may
// name files.
func (s *PotatoService) notifyWaiting(run int64, waiting int) {
	if s.deps.Notifier == nil {
		return
	}
	title, body := waitingText(waiting)
	if err := s.deps.Notifier.Notify(title, body); err == nil {
		return
	}
	s.mu.Lock()
	if s.hostID != run || s.hostNotifyFailed {
		s.mu.Unlock()
		return
	}
	s.hostNotifyFailed = true
	s.mu.Unlock()
	s.emitLog("host", run, "couldn't show a notification for friends waiting to join; they're listed here")
}

func waitingText(waiting int) (title, body string) {
	title = "A friend is waiting to join"
	if waiting != 1 {
		title = fmt.Sprintf("%d friends are waiting to join", waiting)
	}
	return title, "Open Potato to allow or deny."
}
