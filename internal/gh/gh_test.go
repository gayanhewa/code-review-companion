package gh

import (
	"strings"
	"testing"
)

func TestA_review_with_no_inline_comments_leaves_the_comments_field_out(t *testing.T) {
	req, _ := reviewRequest("aaa111", "APPROVE", "", nil)

	if strings.Contains(string(req), "comments") {
		t.Errorf("request carries a comments field: %s", req)
	}
}

func TestA_review_with_inline_comments_sends_them(t *testing.T) {
	req, _ := reviewRequest("aaa111", "REQUEST_CHANGES", "", []Comment{{Path: "limit.go", Line: 42, Side: "RIGHT", Body: "Key by tenant"}})

	if !strings.Contains(string(req), `"comments":[{"path":"limit.go","line":42,"side":"RIGHT","body":"Key by tenant"}]`) {
		t.Errorf("request: %s", req)
	}
}
