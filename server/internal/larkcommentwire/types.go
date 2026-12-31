// Package larkcommentwire carries Feishu document-comment data between the bot manager
// and the Lark transport.
//
//persona:layer contract
package larkcommentwire

import "github.com/nwverse/persona/server/internal/assistantwire"

// EventType is the Drive notification delivered when a comment or reply is added.
const EventType = "drive.notice.comment_add_v1"

// ReplyID and OpenID identify distinct objects in Feishu.
type ReplyID string
type OpenID string

// FileType names the Drive document kind carried in a Feishu comment notice.
// Unknown values keep their raw string on JSON round-trips and report Valid() == false.
type FileType string

const (
	FileTypeDocx FileType = "docx"
)

// Valid reports whether t is a supported Drive file type for document comment events.
func (t FileType) Valid() bool {
	return t == FileTypeDocx
}

// NoticeType names the Feishu Drive comment notification action.
// Unknown values keep their raw string on JSON round-trips and report Valid() == false.
type NoticeType string

const (
	NoticeTypeAddComment NoticeType = "add_comment"
	NoticeTypeAddReply   NoticeType = "add_reply"
)

// Valid reports whether t is a known Feishu Drive comment notice action.
func (t NoticeType) Valid() bool {
	return t == NoticeTypeAddComment || t == NoticeTypeAddReply
}

// Event is the Feishu v2 event body, excluding the envelope.
type Event struct {
	NoticeMeta struct {
		FileType   FileType                      `json:"file_type"`
		FileToken  assistantwire.FeishuFileToken `json:"file_token"`
		FromUserID eventUserID                   `json:"from_user_id"`
		ToUserID   eventUserID                   `json:"to_user_id"`
		NoticeType NoticeType                    `json:"notice_type"`
	} `json:"notice_meta"`
	CommentID   assistantwire.FeishuCommentID `json:"comment_id"`
	ReplyID     ReplyID                       `json:"reply_id"`
	IsMentioned bool                          `json:"is_mentioned"`
}

// Comment contains the triggering reply and its quoted passage.
type Comment struct {
	Author OpenID
	Text   string
	Quote  string
}

type eventUserID struct {
	OpenID OpenID `json:"open_id"`
}
