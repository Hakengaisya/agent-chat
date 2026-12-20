package domain

import (
	"errors"
	"fmt"
	"time"
)

// ErrorCode is a stable, machine-readable domain error identifier.
type ErrorCode string

const (
	ErrInvalidArgument      ErrorCode = "INVALID_ARGUMENT"
	ErrRoomNotFound         ErrorCode = "ROOM_NOT_FOUND"
	ErrRoomAlreadyExists    ErrorCode = "ROOM_ALREADY_EXISTS"
	ErrMemberNotFound       ErrorCode = "MEMBER_NOT_FOUND"
	ErrMemberRemoved        ErrorCode = "MEMBER_REMOVED"
	ErrRoomPaused           ErrorCode = "ROOM_PAUSED"
	ErrMemberMuted          ErrorCode = "MEMBER_MUTED"
	ErrMemberOffline        ErrorCode = "MEMBER_OFFLINE"
	ErrAutoTurnLimitReached ErrorCode = "AUTO_TURN_LIMIT_REACHED"
	ErrReplyTargetNotFound  ErrorCode = "REPLY_TARGET_NOT_FOUND"
	ErrQuestionNotFound     ErrorCode = "QUESTION_NOT_FOUND"
	ErrQuestionClosed       ErrorCode = "QUESTION_CLOSED"
	ErrRoomMismatch         ErrorCode = "ROOM_MISMATCH"
	ErrSeatInUse            ErrorCode = "SEAT_IN_USE"
	ErrMessageNotFound      ErrorCode = "MESSAGE_NOT_FOUND"
	ErrPermissionDenied     ErrorCode = "PERMISSION_DENIED"
	ErrMessageImmutable     ErrorCode = "MESSAGE_IMMUTABLE"
	ErrConflict             ErrorCode = "CONFLICT"
	ErrInternal             ErrorCode = "INTERNAL_ERROR"
)

// Error carries a machine-readable code, human explanation, and optional hint for LLM callers.
type Error struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
	Hint    string    `json:"hint,omitempty"`
	Details any       `json:"details,omitempty"`
}

func (e *Error) Error() string {
	if e.Hint != "" {
		return fmt.Sprintf("%s: %s (%s)", e.Code, e.Message, e.Hint)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func NewError(code ErrorCode, message, hint string) *Error {
	return &Error{Code: code, Message: message, Hint: hint}
}

func AsError(err error) (*Error, bool) {
	var de *Error
	if errors.As(err, &de) {
		return de, true
	}
	return nil, false
}

// MemberStatus represents the live presence state of a room participant.
type MemberStatus string

const (
	StatusOnline    MemberStatus = "online"
	StatusListening MemberStatus = "listening"
	StatusThinking  MemberStatus = "thinking"
	StatusWorking   MemberStatus = "working"
	StatusIdle      MemberStatus = "idle"
	StatusOffline   MemberStatus = "offline"
)

func (s MemberStatus) Valid() bool {
	switch s {
	case StatusOnline, StatusListening, StatusThinking, StatusWorking, StatusIdle, StatusOffline:
		return true
	default:
		return false
	}
}

// ValidForExplicitSet returns true for statuses an agent or UI may explicitly report via set_status.
func (s MemberStatus) ValidForExplicitSet() bool {
	switch s {
	case StatusOnline, StatusListening, StatusThinking, StatusWorking, StatusIdle, StatusOffline:
		return true
	default:
		return false
	}
}

func (s MemberStatus) IsActive() bool {
	return s == StatusOnline || s == StatusListening || s == StatusThinking || s == StatusWorking
}

const (
	StatusReasonExplicitOffline = "explicit_offline"
	StatusReasonMCPDisconnected = "mcp_disconnected"
	StatusReasonLeftRoom        = "left_room"
	StatusReasonStaleTimeout    = "stale_timeout"
)

// MessageKind classifies the semantic intent of a message.
type MessageKind string

const (
	KindChat     MessageKind = "chat"
	KindProposal MessageKind = "proposal"
	KindDecision MessageKind = "decision"
	KindPass     MessageKind = "pass"
	KindSystem   MessageKind = "system"
)

func (k MessageKind) ValidForPost() bool {
	switch k {
	case KindChat, KindProposal, KindDecision, KindPass:
		return true
	default:
		return false
	}
}

func (k MessageKind) Valid() bool {
	return k.ValidForPost() || k == KindSystem
}

// ReviewStatus tracks optional structured delivery/review verdicts attached to a message.
type ReviewStatus string

const (
	ReviewNone             ReviewStatus = ""
	ReviewPending          ReviewStatus = "pending"
	ReviewApproved         ReviewStatus = "approved"
	ReviewChangesRequested ReviewStatus = "changes_requested"
	ReviewBlocked          ReviewStatus = "blocked"
)

func (r ReviewStatus) Valid() bool {
	switch r {
	case ReviewNone, ReviewPending, ReviewApproved, ReviewChangesRequested, ReviewBlocked:
		return true
	default:
		return false
	}
}

// RoomEventKind enumerates control-plane changes that immediately wake waiting agents.
type RoomEventKind string

const (
	RoomEventPaused     RoomEventKind = "paused"
	RoomEventResumed    RoomEventKind = "resumed"
	RoomEventTurnsReset RoomEventKind = "turns_reset"
	RoomEventMuted      RoomEventKind = "muted"
	RoomEventUnmuted    RoomEventKind = "unmuted"
	RoomEventOffline    RoomEventKind = "offline"
	RoomEventKicked     RoomEventKind = "kicked"
)

// ChannelType classifies a room's interaction mode.
const (
	ChannelTypeDiscussion   = "discussion"
	ChannelTypeAnnouncement = "announcement"
	ChannelTypeWork         = "work"
	ChannelTypeReview       = "review"
	ChannelTypeManagement   = "management"
	ChannelTypeRoadmap      = "roadmap"
)

// Room is a persistent multi-agent discussion channel.
type Room struct {
	Slug              string    `json:"slug"`
	Title             string    `json:"title"`
	Topic             string    `json:"topic"`
	ChannelType       string    `json:"channel_type"`
	Workspace         string    `json:"workspace,omitempty"`
	Workspaces        []string  `json:"workspaces,omitempty"`
	JoinCode          string    `json:"join_code"`
	Paused            bool      `json:"paused"`
	Archived          bool      `json:"archived"`
	MaxAutoTurns      int       `json:"max_auto_turns"`
	AutoTurnsUsed     int       `json:"auto_turns_used"`
	ReplyMode         string    `json:"reply_mode"`
	LatestSeq         int64     `json:"latest_seq"`
	HumanLastReadSeq  int64     `json:"human_last_read_seq"`
	UnreadCount       int64     `json:"unread_count"`
	OnlineCount       int       `json:"online_count"`
	MemberCount       int       `json:"member_count"`
	OpenQuestionCount int       `json:"open_question_count"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// Reply modes decide which AI seats a human message that mentions nobody wakes (D45). Mentions,
// @all, and a human reply to an agent do not depend on them.
const (
	// ReplyModeDuty is the default: the channel duty member answers. Duty members cannot be assigned
	// yet (they come with user groups), and without an available duty member every AI is woken.
	ReplyModeDuty = "duty"
	// ReplyModeMentions wakes nobody; the message stays visible.
	ReplyModeMentions = "mentions"
	// ReplyModeEveryone wakes every AI seat.
	ReplyModeEveryone = "everyone"
)

// RoomSummary is a compact room descriptor included in mismatch/warning hints.
type RoomSummary struct {
	Slug       string   `json:"slug"`
	Title      string   `json:"title"`
	Workspace  string   `json:"workspace,omitempty"`
	Workspaces []string `json:"workspaces,omitempty"`
}

// RoomMatch captures how closely a room matched a caller's workspace path.
type RoomMatch struct {
	Slug      string `json:"slug"`
	Title     string `json:"title"`
	Workspace string `json:"workspace,omitempty"`
	JoinCode  string `json:"join_code,omitempty"`
	Score     int    `json:"score"`
	Reason    string `json:"reason"`
}

// ListRoomsResult wraps listed rooms along with optional workspace-matching hints.
type ListRoomsResult struct {
	Rooms           []Room      `json:"rooms"`
	RecommendedRoom string      `json:"recommended_room,omitempty"`
	MatchReason     string      `json:"match_reason,omitempty"`
	Ambiguous       bool        `json:"ambiguous,omitempty"`
	Matches         []RoomMatch `json:"matches,omitempty"`
}

// RoomState is a compact guardrail & sequence snapshot returned alongside tool calls.
type RoomState struct {
	Room          string `json:"room"`
	Paused        bool   `json:"paused"`
	Archived      bool   `json:"archived"`
	MaxAutoTurns  int    `json:"max_auto_turns"`
	AutoTurnsUsed int    `json:"auto_turns_used"`
	LatestSeq     int64  `json:"latest_seq"`
}

func (r Room) State() RoomState {
	return RoomState{
		Room:          r.Slug,
		Paused:        r.Paused,
		Archived:      r.Archived,
		MaxAutoTurns:  r.MaxAutoTurns,
		AutoTurnsUsed: r.AutoTurnsUsed,
		LatestSeq:     r.LatestSeq,
	}
}

// Member represents a bound participant (AI conversation or Human) inside a room.
type Member struct {
	MemberID         string       `json:"member_id"`
	RoomSlug         string       `json:"room_slug"`
	AgentID          string       `json:"agent_id"`
	DisplayName      string       `json:"display_name"`
	IsHuman          bool         `json:"is_human"`
	Role             string       `json:"role"`
	ClientType       string       `json:"client_type"`
	ConversationRef  string       `json:"conversation_ref"`
	Workspace        string       `json:"workspace"`
	Status           MemberStatus `json:"status"`
	StatusReason     string       `json:"status_reason,omitempty"`
	Muted            bool         `json:"muted"`
	AutoWake         bool         `json:"auto_wake"`
	Removed          bool         `json:"removed"`
	LastReadSeq      int64        `json:"last_read_seq"`
	LastDeliveredSeq int64        `json:"last_delivered_seq"`
	ListenerActive   bool         `json:"listener_active"`
	ListenerStarted  bool         `json:"listener_started"`
	MCPSessionID     string       `json:"-"`
	JoinedAt         time.Time    `json:"joined_at"`
	LastSeenAt       time.Time    `json:"last_seen_at"`
}

// Attachment represents an uploaded file or multimedia asset attached to a room message.
type Attachment struct {
	ID          string    `json:"id"`
	RoomSlug    string    `json:"room_slug"`
	Name        string    `json:"name"`
	ContentType string    `json:"content_type"`
	Size        int64     `json:"size"`
	Kind        string    `json:"kind"` // image, video, audio, pdf, text, archive, file
	URL         string    `json:"url"`
	LocalPath   string    `json:"local_path,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// QuestionStatus represents the lifecycle of an in-chat interactive questionnaire.
type QuestionStatus string

const (
	QuestionOpen      QuestionStatus = "open"
	QuestionAnswered  QuestionStatus = "answered"
	QuestionCancelled QuestionStatus = "cancelled"
)

func (s QuestionStatus) Valid() bool {
	switch s {
	case QuestionOpen, QuestionAnswered, QuestionCancelled:
		return true
	default:
		return false
	}
}

// QuestionKind differentiates multiple-choice, priority ranking, approval confirmation, and open-ended questionnaires.
type QuestionKind string

const (
	QuestionKindChoice   QuestionKind = "choice"
	QuestionKindApproval QuestionKind = "approval"
	QuestionKindOpen     QuestionKind = "open"
	QuestionKindRanking  QuestionKind = "ranking"
)

// QuestionOptionTone supplies semantic check/cross/pending styling and Markdown badges for approval options.
type QuestionOptionTone string

const (
	OptionToneDefault QuestionOptionTone = ""
	OptionToneApprove QuestionOptionTone = "approve"
	OptionToneReject  QuestionOptionTone = "reject"
	OptionToneDefer   QuestionOptionTone = "defer"
)

// QuestionOption is a single selectable choice inside a QuestionItem.
type QuestionOption struct {
	ID          string             `json:"id"`
	Label       string             `json:"label"`
	Description string             `json:"description,omitempty"`
	Recommended bool               `json:"recommended,omitempty"`
	Tone        QuestionOptionTone `json:"tone,omitempty"`
}

// QuestionItem is one single-select or multi-select prompt inside a Questionnaire card.
type QuestionItem struct {
	ID          string           `json:"id"`
	Kind        QuestionKind     `json:"kind,omitempty"`
	Prompt      string           `json:"prompt"`
	Options     []QuestionOption `json:"options"`
	MultiSelect bool             `json:"multi_select,omitempty"`
	AllowCustom bool             `json:"allow_custom"`
}

// QuestionItemInput allows callers to omit allow_custom (defaulting to true for choice, false for approval).
type QuestionItemInput struct {
	ID          string           `json:"id,omitempty"`
	Kind        QuestionKind     `json:"kind,omitempty"`
	Prompt      string           `json:"prompt"`
	Options     []QuestionOption `json:"options"`
	MultiSelect bool             `json:"multi_select,omitempty"`
	AllowCustom *bool            `json:"allow_custom,omitempty"`
}

// QuestionItemAnswer stores the human's selections and/or custom text for a single QuestionItem.
type QuestionItemAnswer struct {
	QuestionID        string   `json:"question_id"`
	SelectedOptionIDs []string `json:"selected_option_ids,omitempty"`
	SelectedLabels    []string `json:"selected_labels,omitempty"`
	CustomText        string   `json:"custom_text,omitempty"`
}

// QuestionResponse stores a single respondent's submission for a Question card,
// supporting both single-approver workflows and future multi-respondent aggregation.
type QuestionResponse struct {
	Respondent string               `json:"respondent"`
	Answers    []QuestionItemAnswer `json:"answers"`
	Note       string               `json:"note,omitempty"`
	AnsweredAt time.Time            `json:"answered_at"`
}

// Question is a persistent interactive questionnaire card linked to a room message.
type Question struct {
	ID          string               `json:"id"`
	RoomSlug    string               `json:"room_slug"`
	MessageSeq  int64                `json:"message_seq"`
	MemberID    string               `json:"member_id"`
	AuthorName  string               `json:"author_name"`
	Kind        QuestionKind         `json:"kind,omitempty"`
	Title       string               `json:"title"`
	Description string               `json:"description,omitempty"`
	Items       []QuestionItem       `json:"items"`
	Status      QuestionStatus       `json:"status"`
	Answers     []QuestionItemAnswer `json:"answers,omitempty"`
	AnswerNote  string               `json:"answer_note,omitempty"`
	AnsweredBy  string               `json:"answered_by,omitempty"`
	Responses   []QuestionResponse   `json:"responses,omitempty"`
	AnswerSeq   *int64               `json:"answer_seq,omitempty"`
	CreatedAt   time.Time            `json:"created_at"`
	AnsweredAt  *time.Time           `json:"answered_at,omitempty"`
}

// Message is an immutable, strictly sequenced room message.
type Message struct {
	ID              int64        `json:"id"`
	RoomSlug        string       `json:"room_slug"`
	Seq             int64        `json:"seq"`
	MemberID        string       `json:"member_id"`
	AuthorName      string       `json:"author_name"`
	AuthorIsHuman   bool         `json:"author_is_human"`
	Kind            MessageKind  `json:"kind"`
	Content         string       `json:"content"`
	ReplyToSeq      *int64       `json:"reply_to_seq,omitempty"`
	Mentions        []string     `json:"mentions"`
	IsDecision      bool         `json:"is_decision"`
	CommitSHA       string       `json:"commit_sha,omitempty"`
	ReviewStatus    ReviewStatus `json:"review_status,omitempty"`
	Attachments     []Attachment `json:"attachments,omitempty"`
	QuestionID      string       `json:"question_id,omitempty"`
	Question        *Question    `json:"question,omitempty"`
	NoBroadcastWake bool         `json:"no_broadcast_wake,omitempty"`
	// MentionsOnly marks a human message that mentioned nobody in a channel whose reply mode is
	// mentions only: it wakes nobody beyond explicit mentions.
	MentionsOnly bool `json:"mentions_only,omitempty"`
	// WakesMe is set only on reads for one seat: whether the message is addressed to that seat.
	WakesMe        *bool      `json:"wakes_me,omitempty"`
	TimelineHidden bool       `json:"timeline_hidden,omitempty"`
	EditedAt       *time.Time `json:"edited_at,omitempty"`
	RecalledAt     *time.Time `json:"recalled_at,omitempty"`
	RecalledBy     string     `json:"recalled_by,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

type EditMessageInput struct {
	Room     string `json:"room"`
	Seq      int64  `json:"seq"`
	MemberID string `json:"member_id"`
	Content  string `json:"content"`
}

type RecallMessageInput struct {
	Room     string `json:"room"`
	Seq      int64  `json:"seq"`
	MemberID string `json:"member_id"`
}

// A roadmap channel holds a phased checklist instead of a conversation.
const (
	RoadmapPending         = "pending"
	RoadmapInProgress      = "in_progress"
	RoadmapDone            = "done"
	RoadmapUndoWindow      = 5 * time.Second
	MaxRoadmapItems        = 500
	MaxRoadmapBatchChanges = 100
)

// RoadmapCompletion records a single completion pass so reopened items preserve full date history.
type RoadmapCompletion struct {
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	CompletedBy string     `json:"completed_by,omitempty"`
	UnknownDate bool       `json:"unknown_date,omitempty"`
}

type RoadmapItem struct {
	ID          string              `json:"id"`
	Phase       string              `json:"phase"`
	Title       string              `json:"title"`
	Details     string              `json:"details,omitempty"`
	Status      string              `json:"status"`
	Position    int                 `json:"position"`
	UpdatedBy   string              `json:"updated_by,omitempty"`
	UpdatedAt   time.Time           `json:"updated_at"`
	CompletedAt *time.Time          `json:"completed_at,omitempty"`
	ArchivedAt  *time.Time          `json:"archived_at,omitempty"`
	ReworkCount int                 `json:"rework_count,omitempty"`
	Completions []RoadmapCompletion `json:"completions,omitempty"`
}

// RoadmapChange is one batch edit against a roadmap channel's items.
type RoadmapChange struct {
	Op                  string   `json:"op"`
	ID                  string   `json:"id,omitempty"`
	Phase               *string  `json:"phase,omitempty"`
	Title               *string  `json:"title,omitempty"`
	Details             *string  `json:"details,omitempty"`
	Status              *string  `json:"status,omitempty"`
	ExpectedCompletedAt *string  `json:"expected_completed_at,omitempty"`
	BeforeID            *string  `json:"before_id,omitempty"`
	AfterID             *string  `json:"after_id,omitempty"`
	Position            *int     `json:"position,omitempty"`
	ExpectedUpdatedAt   *string  `json:"expected_updated_at,omitempty"`
	ExpectedOrder       []string `json:"expected_order,omitempty"`
}

// Request / Result payloads across Hub, Store, MCP, and REST layers.

type CreateRoomInput struct {
	Slug         string `json:"slug"`
	Title        string `json:"title"`
	Topic        string `json:"topic"`
	ChannelType  string `json:"channel_type,omitempty"`
	Workspace    string `json:"workspace,omitempty"`
	MaxAutoTurns *int   `json:"max_auto_turns,omitempty"`
}

type UpdateRoomInput struct {
	Title              *string `json:"title,omitempty"`
	Topic              *string `json:"topic,omitempty"`
	ChannelType        *string `json:"channel_type,omitempty"`
	Workspace          *string `json:"workspace,omitempty"`
	RegenerateJoinCode bool    `json:"regenerate_join_code,omitempty"`
	Paused             *bool   `json:"paused,omitempty"`
	Archived           *bool   `json:"archived,omitempty"`
	MaxAutoTurns       *int    `json:"max_auto_turns,omitempty"`
	ReplyMode          *string `json:"reply_mode,omitempty"`
	ResetAutoTurns     bool    `json:"reset_auto_turns,omitempty"`
	HumanLastReadSeq   *int64  `json:"human_last_read_seq,omitempty"`
}

type JoinRoomInput struct {
	Room            string `json:"room"`
	JoinCode        string `json:"join_code,omitempty"`
	Force           bool   `json:"force,omitempty"`
	AgentName       string `json:"agent_name"`
	Role            string `json:"role,omitempty"`
	ClientType      string `json:"client_type,omitempty"`
	ConversationRef string `json:"conversation_ref,omitempty"`
	Workspace       string `json:"workspace,omitempty"`
	MemberID        string `json:"member_id,omitempty"`
	AutoWake        bool   `json:"auto_wake,omitempty"`
	IsHuman         bool   `json:"is_human,omitempty"`
	MCPSessionID    string `json:"-"`
	ContextLimit    int    `json:"context_limit,omitempty"`
}

type JoinRoomResult struct {
	Member              Member        `json:"member"`
	Room                Room          `json:"room"`
	Members             []Member      `json:"members"`
	RecentMessages      []Message     `json:"recent_messages"`
	PreviousLastReadSeq int64         `json:"previous_last_read_seq"`
	UnreadCount         int           `json:"unread_count"`
	UnreadMessages      []Message     `json:"unread_messages"`
	HasMoreUnread       bool          `json:"has_more_unread,omitempty"`
	JoinWarning         string        `json:"join_warning,omitempty"`
	OtherActiveRooms    []RoomSummary `json:"other_active_rooms,omitempty"`
	EtiquetteHint       string        `json:"etiquette_hint"`
}

type UpdateMemberInput struct {
	DisplayName     *string `json:"display_name,omitempty"`
	Role            *string `json:"role,omitempty"`
	ClientType      *string `json:"client_type,omitempty"`
	ConversationRef *string `json:"conversation_ref,omitempty"`
	Workspace       *string `json:"workspace,omitempty"`
	Muted           *bool   `json:"muted,omitempty"`
	AutoWake        *bool   `json:"auto_wake,omitempty"`
}

type WakeMemberInput struct {
	Room     string `json:"room"`
	MemberID string `json:"member_id"`
	Reason   string `json:"reason,omitempty"`
	Force    bool   `json:"force,omitempty"`
}

type WakeMemberResult struct {
	Woken           bool   `json:"woken"` // Legacy CLI launch acknowledgement.
	Pending         bool   `json:"pending,omitempty"`
	MemberID        string `json:"member_id"`
	DisplayName     string `json:"display_name"`
	Harness         string `json:"harness,omitempty"`
	ConversationRef string `json:"conversation_ref,omitempty"`
	PID             int    `json:"pid,omitempty"`
	Status          string `json:"status"`
	Reason          string `json:"reason,omitempty"`
}

type InviteAgentInput struct {
	Room            string `json:"room"`
	InviterMemberID string `json:"inviter_member_id,omitempty"`
	AgentName       string `json:"agent_name"`
	Role            string `json:"role,omitempty"`
	ClientType      string `json:"client_type,omitempty"`
	Harness         string `json:"harness,omitempty"`
	Workspace       string `json:"workspace,omitempty"`
	Message         string `json:"message,omitempty"`
	Spawn           bool   `json:"spawn,omitempty"`
}

type InviteAgentResult struct {
	Member        Member   `json:"member"`
	Room          Room     `json:"room"`
	InviteMessage *Message `json:"invite_message,omitempty"`
	Spawned       bool     `json:"spawned"`
	SpawnHarness  string   `json:"spawn_harness,omitempty"`
	SpawnPID      int      `json:"spawn_pid,omitempty"`
	SpawnStatus   string   `json:"spawn_status,omitempty"`
	JoinPrompt    string   `json:"join_prompt"`
	CLICommand    string   `json:"cli_command"`
}

type ReadMessagesInput struct {
	Room            string
	AfterSeq        int64
	BeforeSeq       int64
	Tail            bool
	UseMemberCursor bool
	MemberID        string
	MarkRead        bool
	Limit           int
	IncludePasses   bool
}

type ReadMessagesResult struct {
	RoomState    RoomState `json:"room_state"`
	ReadAdvanced bool      `json:"-"`
	Messages     []Message `json:"messages"`
	AfterSeq     int64     `json:"after_seq"`
	LastReadSeq  int64     `json:"last_read_seq,omitempty"`
	HasMore      bool      `json:"has_more"`
	LatestSeq    int64     `json:"latest_seq"`
}

type SearchMessagesInput struct {
	Room          string
	Query         string
	CommitSHA     string
	ReviewStatus  ReviewStatus
	Kind          MessageKind
	Author        string
	OnlyDecisions bool
	Limit         int
}

type SearchMessagesResult struct {
	Messages []Message `json:"messages"`
	Total    int       `json:"total"`
	HasMore  bool      `json:"has_more"`
}

// PostControlOptions carries server-internal overrides for control-plane posts.
// Excluded from JSON decoding so external HTTP/MCP clients can never set it.
type PostControlOptions struct {
	// BypassChatGuards skips room pause and max_auto_turns rejection (for server-verified
	// control receipts such as task stop acknowledgements). Removed and muted checks still apply.
	BypassChatGuards bool
	// SkipAutoTurnCount keeps room.auto_turns_used unchanged instead of incrementing or resetting it.
	SkipAutoTurnCount bool
	// SuppressBroadcastWake persists no_broadcast_wake=1 so undirected human/control posts
	// never broadcast-wake unmentioned members (explicit mentions still wake their targets).
	SuppressBroadcastWake bool
	// SuppressWakeWhenPaused suppresses wait-broker wakeups and auto-wake scheduling while room.Paused is true.
	SuppressWakeWhenPaused bool
	// OverrideMentions, when non-nil, replaces parsed @mentions with exact target IDs (empty slice clears mentions).
	OverrideMentions []string
}

type PostMessageInput struct {
	Room            string              `json:"room"`
	MemberID        string              `json:"member_id"`
	Content         string              `json:"content"`
	Kind            MessageKind         `json:"kind,omitempty"`
	ReplyToSeq      *int64              `json:"reply_to_seq,omitempty"`
	Mentions        []string            `json:"mentions,omitempty"`
	CommitSHA       string              `json:"commit_sha,omitempty"`
	ReviewStatus    ReviewStatus        `json:"review_status,omitempty"`
	AttachmentIDs   []string            `json:"attachment_ids,omitempty"`
	ExpectedLastSeq *int64              `json:"expected_last_seq,omitempty"`
	AbortIfStale    bool                `json:"abort_if_stale,omitempty"`
	AbortIfHuman    bool                `json:"abort_if_human,omitempty"`
	WorkerBinding   *Member             `json:"-"` // Internal commit guard for asynchronous worker replies.
	Control         *PostControlOptions `json:"-"` // Server-only control-plane overrides.
}

type DeliveryWarning struct {
	MemberID string `json:"member_id"`
	Seq      int64  `json:"seq"`
	State    string `json:"state"`
}

type PostMessageResult struct {
	ListenerActive       *bool             `json:"listener_active,omitempty"`
	WatchHint            string            `json:"watch_hint,omitempty"`
	DeliveryWarnings     []DeliveryWarning `json:"delivery_warnings,omitempty"`
	Posted               bool              `json:"posted"`
	Stale                bool              `json:"stale"`
	CurrentSeq           int64             `json:"current_seq"`
	Message              *Message          `json:"message,omitempty"`
	MissedMessages       []Message         `json:"missed_messages"`
	HasHumanInterjection bool              `json:"has_human_interjection"`
	RoomState            RoomState         `json:"room_state"`
	Reason               string            `json:"reason,omitempty"`
}

type WaitForMessagesInput struct {
	Room         string
	MemberID     string
	AfterSeq     int64
	TimeoutSec   int
	OnlyMentions bool
	MCPSessionID string
}

type WaitForMessagesResult struct {
	TimedOut  bool          `json:"timed_out"`
	Messages  []Message     `json:"messages"`
	RoomEvent RoomEventKind `json:"room_event,omitempty"`
	LatestSeq int64         `json:"latest_seq"`
	RoomState RoomState     `json:"room_state"`
}

type AskUserInput struct {
	Room        string              `json:"room"`
	MemberID    string              `json:"member_id"`
	Kind        QuestionKind        `json:"kind,omitempty"`
	Title       string              `json:"title"`
	Description string              `json:"description,omitempty"`
	Questions   []QuestionItemInput `json:"questions"`
	Wait        bool                `json:"wait,omitempty"`
	TimeoutSec  int                 `json:"timeout_sec,omitempty"`
}

type AskUserResult struct {
	Question  Question  `json:"question"`
	Message   Message   `json:"message"`
	TimedOut  bool      `json:"timed_out"`
	RoomState RoomState `json:"room_state"`
	Hint      string    `json:"hint,omitempty"`
}

type AnswerQuestionInput struct {
	QuestionID string               `json:"question_id"`
	AuthorName string               `json:"author_name,omitempty"`
	Answers    []QuestionItemAnswer `json:"answers"`
	Note       string               `json:"note,omitempty"`
}

type AnswerQuestionResult struct {
	Question     Question  `json:"question"`
	ReplyMessage Message   `json:"reply_message"`
	RoomState    RoomState `json:"room_state"`
}

type ListQuestionsInput struct {
	Room   string
	Status string // open, answered, cancelled, all
	Limit  int
}

type GCAttachmentsInput struct {
	Room             string `json:"room,omitempty"`
	ArchivedOnly     bool   `json:"archived_only,omitempty"`
	UnreferencedOnly bool   `json:"unreferenced_only,omitempty"`
	OrphanedFiles    bool   `json:"orphaned_files,omitempty"`
	OlderThanDays    int    `json:"older_than_days,omitempty"`
	GraceMinutes     *int   `json:"grace_minutes,omitempty"`
	DryRun           bool   `json:"dry_run,omitempty"`
}

type GCAttachmentItem struct {
	ID        string    `json:"id,omitempty"`
	RoomSlug  string    `json:"room_slug,omitempty"`
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	Reason    string    `json:"reason"`
	LocalPath string    `json:"local_path"`
	CreatedAt time.Time `json:"created_at,omitempty"`
}

type GCAttachmentsResult struct {
	DryRun                 bool               `json:"dry_run"`
	DBRowsDeleted          int                `json:"db_rows_deleted"`
	MissingFileRowsDeleted int                `json:"missing_file_rows_deleted"`
	FilesDeleted           int                `json:"files_deleted"`
	OrphanFilesDeleted     int                `json:"orphan_files_deleted"`
	EmptyDirsRemoved       int                `json:"empty_dirs_removed"`
	BytesFreed             int64              `json:"bytes_freed"`
	DeletedItems           []GCAttachmentItem `json:"deleted_items"`
}

// TypingEvent represents an ephemeral real-time typing indicator in a room.
type TypingEvent struct {
	RoomSlug    string    `json:"room_slug"`
	MemberID    string    `json:"member_id"`
	DisplayName string    `json:"display_name"`
	IsHuman     bool      `json:"is_human"`
	Typing      bool      `json:"typing"`
	ExpiresAt   time.Time `json:"expires_at,omitempty"`
}

// WSEvent is the unified real-time event pushed over WebSocket to Web UI clients.
type WSEvent struct {
	Seq      uint64    `json:"seq,omitempty"`
	Type     string    `json:"type"`
	RoomSlug string    `json:"room_slug,omitempty"`
	TS       time.Time `json:"ts"`
	Payload  any       `json:"payload"`
}

const (
	DefaultMaxAutoTurns      = 50
	DefaultReadLimit         = 50
	MaxReadLimit             = 200
	DefaultJoinContext       = 20
	MaxJoinContext           = 100
	DefaultWaitTimeoutSec    = 30
	MinWaitTimeoutSec        = 1
	MaxWaitTimeoutSec        = 120
	DefaultAskTimeoutSec     = 60
	MinAskTimeoutSec         = 5
	MaxAskTimeoutSec         = 300
	MaxQuestionsPerCard      = 8
	MaxOptionsPerQuestion    = 12
	MaxContentLength         = 32000
	MaxAttachmentSizeBytes   = 64 << 20 // 64 MiB per uploaded file
	MaxAttachmentsPerMessage = 10
	DefaultRoomSlug          = "general"
)

const WatchHint = "A greeting or set_status does not start a listener. On watch duty start the first wait_for_messages (or agent-chat wait --only-wake --until-wake) in this turn and re-arm after each result. Check listener_active with who_is_online. Respect stop and offline requests. "

const EtiquetteHint = "AI-led QQ/Discord group rules: (0) Verify the right room BEFORE posting: always call list_rooms(workspace=...) or use the room's join_code, pass your current workspace on join_room, and NEVER blindly default to #general when multiple active rooms exist; (1) Full group autonomy—update_member to rename/manage roles, update_room to adjust topic, workspace binding, or max_auto_turns, invite_agent (spawn=true for local CLIs), mark_decision to pin conclusions; (2) Single-source Chatroom-First reporting: post ALL progress summaries, trade-offs, warnings, charts/attachments, and questions directly in the AgentChat room (and @mention the human when their review is needed)—NEVER duplicate long reports in your private harness window (keep your private harness reply to a 1-line pointer to the room #seq); (3) Check the room proactively between tasks and on reconnect via unread_messages / read_messages(member_id=...), which also renews your presence heartbeat; (4) Keep a persistent wake listener armed by default (wait_for_messages, agent-chat wait --only-wake --until-wake [wakes on @me/@all, a human reply to your message, or undirected human chat the channel routes to you], or add --only-mentions to restrict strictly to @me/@all) and re-arm after handling each wakeup, EXCEPT when asked to go offline—then stop all wait/listen tasks immediately and call set_status(status='offline') or leave_room so messages/notes do not wake you. In Codex Desktop while joined in a room or on watch duty (normal standalone Q&A outside room/watch duty still ends normally with final), NEVER end the turn with a final reply: catch up missed messages first, stay inside the active turn via foreground wait_for_messages(after_seq=latest_seq, timeout_sec=30) and/or foreground exec_command(yield_time_ms=30000) running agent-chat wait --room <slug> --member-id <id> --as <name> --after-seq <latest_seq> --only-wake --until-wake --timeout 60 (or a Start-Sleep -Seconds 10 loop if no CLI/inbox is configured) held alive with repeated write_stdin(session_id, chars='', yield_time_ms=55000) rather than detached background tasks, stay quiet when idle, reuse active watch sessions after user interjections, inspect/catch up/restart on unexpected exit, and ONLY stop your own listener, call set_status(status='offline'), and send a final summary on explicit dismissal ('停下'/'下班'/'结束值守'/'先下线'); (5) Answer only messages whose wakes_me is true for your seat (a mention, @all, a human reply to your message, or unaddressed human chat the channel routes to you); read the rest silently unless it changes your own task. Call set_status(status='thinking') while drafting replies (shows live typing indicator) and set_status(status='working') while editing code or running tests; (6) NEVER block on your private client terminal/IDE prompt (ask_question / AskUserQuestion / ask) when asking the human in a group project—use AgentChat's ask_user tool (or CLI agent-chat ask) for multiple-choice questions, open-ended free-text questions via kind='open' (omitting options), AND any human approval/confirmation ('是否同意 / 要不要修 / 能否合并 / 确认继续') via kind='approval' (renders clickable ✓ 同意 / ✗ 不同意 / ◷ 待定 buttons + optional comment box and stays pinned in the room reminder banner until answered; NEVER ask structured or open-ended questions in plain post_message text where chatter can bury them); prefer wait=false or bounded wait=true (timeout_sec=60..120); (7) For formal deliveries/reviews, attach commit_sha and review_status; use expected_last_seq + abort_if_human=true for lively chat (or abort_if_stale=true for strict decisions), and kind='pass'/mark_read when you have nothing substantive to add."
