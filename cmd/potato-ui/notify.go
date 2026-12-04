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

// waitingNotice is an announcement that waiting friends ask to join
// run's share.
type waitingNotice struct {
	run     int64
	waiting int
}

// queueNotice announces, apart from the run's events: showing one may
// wait on the window's thread, which closing the window holds while it
// waits for the run to end. Announcements that queue up meanwhile come
// down to the latest, which has the current count.
func (s *PotatoService) queueNotice(run int64, waiting int) {
	if s.deps.Notifier == nil {
		return
	}
	s.noticeMu.Lock()
	s.notice = &waitingNotice{run: run, waiting: waiting}
	start := !s.noticeBusy
	s.noticeBusy = true
	s.noticeMu.Unlock()
	if start {
		go s.showNotices()
	}
}

func (s *PotatoService) showNotices() {
	for {
		s.noticeMu.Lock()
		n := s.notice
		s.notice = nil
		if n == nil {
			s.noticeBusy = false
			s.noticeMu.Unlock()
			return
		}
		s.noticeMu.Unlock()
		s.notifyWaiting(n.run, n.waiting)
	}
}

// notifyWaiting tells the user that waiting friends ask to join run's
// share, unless the window is closing or the run is over. A failure is
// logged once a run, without its error, which may name files.
func (s *PotatoService) notifyWaiting(run int64, waiting int) {
	if s.closing.Load() {
		return
	}
	s.mu.Lock()
	current := s.hostID == run
	s.mu.Unlock()
	if !current {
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
