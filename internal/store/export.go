package store

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/agent-chat/agent-chat/internal/domain"
)

// ExportRoomMarkdown renders a room's metadata, bound participants, decisions summary,
// and full conversation log into a clean Markdown document.
func (s *Store) ExportRoomMarkdown(ctx context.Context, slug string) (string, error) {
	room, err := s.GetRoom(ctx, slug)
	if err != nil {
		return "", err
	}
	members, err := s.ListMembers(ctx, room.Slug, true)
	if err != nil {
		return "", err
	}

	rows, err := s.reader.QueryContext(ctx, `
		SELECT `+messageSelectCols+` FROM messages
		WHERE room_slug = ?
		ORDER BY seq ASC
	`, room.Slug)
	if err != nil {
		return "", fmt.Errorf("export messages: %w", err)
	}
	defer rows.Close()

	var msgs []domain.Message
	var decisions []domain.Message
	visibleCount := 0
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return "", err
		}
		msgs = append(msgs, m)
		if !m.TimelineHidden {
			visibleCount++
			if m.IsDecision && m.RecalledAt == nil {
				decisions = append(decisions, m)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	s.hydrateMessageQuestions(ctx, msgs)

	memberMap := make(map[string]domain.Member, len(members))
	for _, m := range members {
		memberMap[m.MemberID] = m
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# #%s — %s\n\n", room.Slug, room.Title)
	if room.Topic != "" {
		fmt.Fprintf(&b, "> **Topic / Brief:** %s\n\n", strings.ReplaceAll(room.Topic, "\n", "\n> "))
	}
	fmt.Fprintf(&b, "- **Exported At:** %s\n", time.Now().UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Messages:** %d (Latest Seq: `#%d`)\n", visibleCount, room.LatestSeq)
	fmt.Fprintf(&b, "- **Status:** paused=`%v`, auto_turns=`%d/%d`\n\n", room.Paused, room.AutoTurnsUsed, room.MaxAutoTurns)

	b.WriteString("## Participants & Session Bindings\n\n")
	if len(members) == 0 {
		b.WriteString("_No participants recorded._\n\n")
	} else {
		b.WriteString("| Display Name | Role | Client | Conversation Ref | Workspace | Status |\n")
		b.WriteString("| :--- | :--- | :--- | :--- | :--- | :--- |\n")
		for _, m := range members {
			status := string(m.Status)
			if m.Removed {
				status = "removed"
			} else if m.Muted {
				status += " (muted)"
			}
			fmt.Fprintf(&b, "| %s | %s | `%s` | `%s` | `%s` | %s |\n",
				escapeTableCell(m.DisplayName),
				escapeTableCell(m.Role),
				escapeTableCell(m.ClientType),
				escapeTableCell(m.ConversationRef),
				escapeTableCell(m.Workspace),
				status,
			)
		}
		b.WriteString("\n")
	}

	if room.ChannelType == domain.ChannelTypeRoadmap {
		items, err := s.Roadmap(ctx, room.Slug)
		if err != nil {
			return "", err
		}
		b.WriteString("## Roadmap\n\n")
		if len(items) == 0 {
			b.WriteString("_No roadmap items recorded yet._\n")
			return b.String(), nil
		}
		var (
			phaseOrder []string
			archived   []domain.RoadmapItem
		)
		byPhase := make(map[string][]domain.RoadmapItem)
		for _, it := range items {
			if it.Status == domain.RoadmapDone || it.ArchivedAt != nil {
				archived = append(archived, it)
				continue
			}
			phase := it.Phase
			if phase == "" {
				phase = "General"
			}
			if _, seen := byPhase[phase]; !seen {
				phaseOrder = append(phaseOrder, phase)
			}
			byPhase[phase] = append(byPhase[phase], it)
		}
		if len(phaseOrder) == 0 {
			b.WriteString("_No active roadmap items._\n\n")
		} else {
			for _, phase := range phaseOrder {
				fmt.Fprintf(&b, "### %s\n\n", phase)
				for _, it := range byPhase[phase] {
					box := "[ ]"
					if it.Status == domain.RoadmapInProgress {
						box = "[~]"
					}
					fmt.Fprintf(&b, "- %s %s", box, it.Title)
					if it.ReworkCount > 0 {
						fmt.Fprintf(&b, " [Rework x%d]", it.ReworkCount)
					}
					if it.UpdatedBy != "" {
						fmt.Fprintf(&b, " _(updated by %s)_", it.UpdatedBy)
					}
					b.WriteString("\n")
					if strings.TrimSpace(it.Details) != "" {
						for _, line := range strings.Split(strings.TrimSpace(it.Details), "\n") {
							fmt.Fprintf(&b, "  %s\n", line)
						}
					}
				}
				b.WriteString("\n")
			}
		}
		if len(archived) > 0 {
			sort.SliceStable(archived, func(i, j int) bool {
				ti := archived[i].CompletedAt
				if ti == nil {
					ti = archived[i].ArchivedAt
				}
				tj := archived[j].CompletedAt
				if tj == nil {
					tj = archived[j].ArchivedAt
				}
				switch {
				case ti != nil && tj != nil:
					if !ti.Equal(*tj) {
						return ti.After(*tj)
					}
				case ti != nil:
					return true
				case tj != nil:
					return false
				}
				return archived[i].Position < archived[j].Position
			})
			b.WriteString("## Archived\n\n")
			for _, it := range archived {
				dateLabel := "(unknown date)"
				if ts := it.CompletedAt; ts != nil {
					dateLabel = ts.UTC().Format("2006-01-02")
				} else if it.ArchivedAt != nil {
					dateLabel = it.ArchivedAt.UTC().Format("2006-01-02")
				}
				fmt.Fprintf(&b, "- [x] %s", it.Title)
				if it.Phase != "" {
					fmt.Fprintf(&b, " (%s)", it.Phase)
				}
				fmt.Fprintf(&b, " — completed %s", dateLabel)
				if it.ReworkCount > 0 {
					fmt.Fprintf(&b, " [Rework x%d]", it.ReworkCount)
				}
				if it.UpdatedBy != "" {
					fmt.Fprintf(&b, " _(updated by %s)_", it.UpdatedBy)
				}
				b.WriteString("\n")
				if strings.TrimSpace(it.Details) != "" {
					for _, line := range strings.Split(strings.TrimSpace(it.Details), "\n") {
						fmt.Fprintf(&b, "  %s\n", line)
					}
				}
			}
		}
		return b.String(), nil
	}

	b.WriteString("## Decisions\n\n")
	if len(decisions) == 0 {
		b.WriteString("_No messages marked as Decision yet._\n\n")
	} else {
		for _, d := range decisions {
			fmt.Fprintf(&b, "### Decision #%d — %s (%s)\n\n%s\n\n",
				d.Seq, d.AuthorName, d.CreatedAt.Format("2006-01-02 15:04:05 UTC"), d.Content)
		}
	}

	b.WriteString("## Transcript\n\n")
	if len(msgs) == 0 {
		b.WriteString("_No messages in this room._\n")
		return b.String(), nil
	}

	for _, m := range msgs {
		if m.TimelineHidden {
			continue
		}
		ts := m.CreatedAt.Format("2006-01-02 15:04:05 UTC")
		badges := make([]string, 0, 3)
		if m.AuthorIsHuman {
			badges = append(badges, "HUMAN")
		} else if mem, ok := memberMap[m.MemberID]; ok && mem.ClientType != "" && mem.ClientType != "unknown" {
			badges = append(badges, mem.ClientType)
		}
		if m.RecalledAt == nil && m.Kind != domain.KindChat {
			badges = append(badges, strings.ToUpper(string(m.Kind)))
		}
		if m.RecalledAt == nil && m.IsDecision && m.Kind != domain.KindDecision {
			badges = append(badges, "DECISION")
		}
		if m.CommitSHA != "" {
			badges = append(badges, "commit:"+m.CommitSHA)
		}
		if m.Question != nil {
			badges = append(badges, "QUESTION:"+string(m.Question.Status))
		}
		if m.ReviewStatus != "" {
			badges = append(badges, "review:"+string(m.ReviewStatus))
		}
		if m.RecalledAt != nil {
			badges = append(badges, "RECALLED")
		} else if m.EditedAt != nil {
			badges = append(badges, "EDITED")
		}
		badgeStr := ""
		if len(badges) > 0 {
			badgeStr = " `[" + strings.Join(badges, " · ") + "]`"
		}
		replyStr := ""
		if m.ReplyToSeq != nil {
			replyStr = fmt.Sprintf(" _(reply to #%d)_", *m.ReplyToSeq)
		}

		body := m.Content
		if m.RecalledAt != nil {
			if m.RecalledBy != "" && m.RecalledBy != m.MemberID {
				body = "_(Message recalled by moderator)_"
			} else {
				body = "_(Message recalled)_"
			}
		}
		fmt.Fprintf(&b, "### #%d · %s%s · %s%s\n\n%s\n",
			m.Seq, m.AuthorName, badgeStr, ts, replyStr, body)
		if len(m.Attachments) > 0 {
			if strings.TrimSpace(m.Content) != "" {
				b.WriteString("\n")
			}
			for _, att := range m.Attachments {
				fmt.Fprintf(&b, "- Attachment: `%s` (%s, %d bytes) — `%s`\n", att.Name, att.Kind, att.Size, att.LocalPath)
			}
		}
		if m.Question != nil && m.Question.Status == domain.QuestionAnswered {
			summary := domain.FormatQuestionAnswerMarkdown(
				m.Question.AuthorName,
				m.Question.Title,
				m.Question.Items,
				m.Question.Answers,
				m.Question.AnswerNote,
			)
			if m.Question.AnsweredBy != "" {
				fmt.Fprintf(&b, "\n> **Resolved by %s:**\n>\n> %s\n", m.Question.AnsweredBy, strings.ReplaceAll(summary, "\n", "\n> "))
			} else {
				fmt.Fprintf(&b, "\n> %s\n", strings.ReplaceAll(summary, "\n", "\n> "))
			}
		}
		b.WriteString("\n---\n\n")
	}

	return b.String(), nil
}

func escapeTableCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	if s == "" {
		return "-"
	}
	return s
}
