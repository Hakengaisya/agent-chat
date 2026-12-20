package hub

import "github.com/agent-chat/agent-chat/internal/domain"

// A question waiter keeps its seat alive but cannot receive chat. Only a blocking
// message wait counts here. A zero entry remembers a previous wait since join.
func (s *Service) changeListener(m domain.Member, delta int) bool {
	s.waiterMu.Lock()
	defer s.waiterMu.Unlock()
	n := s.listeners[m.MemberID]
	if delta < 0 && n == 0 {
		return false
	}
	s.listeners[m.MemberID] = n + delta
	return (n == 0) != (n+delta == 0)
}

func (s *Service) resetListener(id string) {
	s.waiterMu.Lock()
	defer s.waiterMu.Unlock()
	if s.listeners[id] == 0 {
		delete(s.listeners, id)
	}
}

func (s *Service) withListener(m domain.Member) domain.Member {
	s.waiterMu.Lock()
	n, seen := s.listeners[m.MemberID]
	s.waiterMu.Unlock()
	m.ListenerStarted = seen && !m.IsHuman && !m.Removed && m.Status != domain.StatusOffline
	m.ListenerActive = m.ListenerStarted && n > 0
	return m
}

func (s *Service) listenerExit(m domain.Member) {
	if !s.changeListener(m, -1) {
		return
	}
	// Publish only the listener fields. The member captured on entry may since
	// have been renamed, muted or taken offline.
	current := s.withListener(m)
	s.emit("member.listener", m.RoomSlug, map[string]any{
		"member_id":        m.MemberID,
		"listener_active":  current.ListenerActive,
		"listener_started": current.ListenerStarted,
	})
}
