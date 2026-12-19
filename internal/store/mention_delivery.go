package store

import "github.com/agent-chat/agent-chat/internal/domain"

func offlineTargets(message *domain.Message, roster []domain.Member) []domain.DeliveryWarning {
	if message == nil || message.Kind == domain.KindPass || message.Kind == domain.KindSystem || len(message.Mentions) == 0 {
		return nil
	}
	targets := make(map[string]bool, len(message.Mentions))
	for _, id := range message.Mentions {
		targets[id] = true
	}
	var warnings []domain.DeliveryWarning
	for _, m := range roster {
		if !targets[m.MemberID] || m.MemberID == message.MemberID || m.IsHuman || m.Removed || m.Status != domain.StatusOffline || m.LastDeliveredSeq >= message.Seq || m.LastReadSeq >= message.Seq {
			continue
		}
		state := "offline_undelivered"
		if m.Muted {
			state = "offline_muted"
		}
		warnings = append(warnings, domain.DeliveryWarning{
			MemberID: m.MemberID,
			Seq:      message.Seq,
			State:    state,
		})
	}
	return warnings
}
