package hub

import "github.com/agent-chat/agent-chat/internal/domain"

// A seat can rejoin before its old waits return. Only waits sharing the same
// state may update each other. A pending database check is not a live wait.
type listenerState struct {
	pending, active int
	started         bool
}

func (s *Service) prepareListener(id string) *listenerState {
	s.waiterMu.Lock()
	defer s.waiterMu.Unlock()
	state := s.listeners[id]
	if state == nil {
		state = &listenerState{}
		s.listeners[id] = state
	}
	state.pending++
	return state
}

func (s *Service) armListener(id string, state *listenerState, ok bool) (current, first bool) {
	s.waiterMu.Lock()
	defer s.waiterMu.Unlock()
	state.pending--
	if s.listeners[id] != state {
		return false, false
	}
	if !ok {
		if !state.started && state.pending == 0 {
			delete(s.listeners, id)
		}
		return false, false
	}
	state.active++
	state.started = true
	return true, state.active == 1
}

func (s *Service) dropListener(id string) {
	s.waiterMu.Lock()
	defer s.waiterMu.Unlock()
	delete(s.listeners, id)
}

func (s *Service) resetListener(id string) {
	s.waiterMu.Lock()
	defer s.waiterMu.Unlock()
	if state := s.listeners[id]; state != nil && state.active == 0 {
		state.started = false
		if state.pending == 0 {
			delete(s.listeners, id)
		}
	}
}

func (s *Service) canSettleListener(id string, state *listenerState) bool {
	s.waiterMu.Lock()
	defer s.waiterMu.Unlock()
	return s.listeners[id] == state && s.waiterCounts[id] == 0
}

func (s *Service) withListener(m domain.Member) domain.Member {
	s.waiterMu.Lock()
	state := s.listeners[m.MemberID]
	m.ListenerStarted = state != nil && state.started && !m.IsHuman && !m.Removed && m.Status != domain.StatusOffline
	m.ListenerActive = m.ListenerStarted && state.active > 0
	s.waiterMu.Unlock()
	return m
}

func (s *Service) listenerExit(m domain.Member, state *listenerState) bool {
	s.waiterMu.Lock()
	defer s.waiterMu.Unlock()
	if s.listeners[m.MemberID] != state || state.active == 0 {
		return false
	}
	state.active--
	if state.active == 0 {
		// Publish just the listener transition before a new wait can begin.
		s.emit("member.listener", m.RoomSlug, map[string]any{
			"member_id":        m.MemberID,
			"listener_active":  false,
			"listener_started": true,
		})
	}
	return true
}
