package larkcommentwire_test

import (
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/server/internal/larkcommentwire"
)

func TestEventNoticeMetaEnumsRoundTripAndValidation(t *testing.T) {
	raw := []byte(`{"notice_meta":{"file_type":"docx","file_token":"doc_1","from_user_id":{"open_id":"ou_a"},"to_user_id":{"open_id":"ou_b"},"notice_type":"add_reply"},"comment_id":"c_1","reply_id":"r_1","is_mentioned":true}`)
	var ev larkcommentwire.Event
	if err := json.Unmarshal(raw, &ev); err != nil {
		t.Fatal(err)
	}
	if ev.NoticeMeta.FileType != larkcommentwire.FileTypeDocx || !ev.NoticeMeta.FileType.Valid() {
		t.Fatalf("FileType = %q (valid=%v)", ev.NoticeMeta.FileType, ev.NoticeMeta.FileType.Valid())
	}
	if ev.NoticeMeta.NoticeType != larkcommentwire.NoticeTypeAddReply || !ev.NoticeMeta.NoticeType.Valid() {
		t.Fatalf("NoticeType = %q (valid=%v)", ev.NoticeMeta.NoticeType, ev.NoticeMeta.NoticeType.Valid())
	}
	if !larkcommentwire.NoticeTypeAddComment.Valid() {
		t.Fatal("NoticeTypeAddComment should be valid")
	}
	if larkcommentwire.FileType("sheet").Valid() || larkcommentwire.NoticeType("delete_comment").Valid() {
		t.Fatal("unknown enum values should not be valid")
	}
	// Unknown values round-trip losslessly.
	futureRaw := []byte(`{"notice_meta":{"file_type":"future_doc","notice_type":"future_notice"}}`)
	var future larkcommentwire.Event
	if err := json.Unmarshal(futureRaw, &future); err != nil {
		t.Fatal(err)
	}
	if future.NoticeMeta.FileType != "future_doc" || future.NoticeMeta.FileType.Valid() {
		t.Fatalf("future FileType = %q", future.NoticeMeta.FileType)
	}
	if future.NoticeMeta.NoticeType != "future_notice" || future.NoticeMeta.NoticeType.Valid() {
		t.Fatalf("future NoticeType = %q", future.NoticeMeta.NoticeType)
	}
	out, err := json.Marshal(future)
	if err != nil {
		t.Fatal(err)
	}
	var again larkcommentwire.Event
	if err := json.Unmarshal(out, &again); err != nil {
		t.Fatal(err)
	}
	if again.NoticeMeta.FileType != "future_doc" || again.NoticeMeta.NoticeType != "future_notice" {
		t.Fatalf("round-trip lost unknown values: %+v", again.NoticeMeta)
	}
}
