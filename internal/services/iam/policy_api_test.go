package iam

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFlexInt(t *testing.T) {
	for in, want := range map[string]int64{`3`: 3, `"7"`: 7, `null`: 0, `""`: 0} {
		var v flexInt
		if err := json.Unmarshal([]byte(in), &v); err != nil || int64(v) != want {
			t.Errorf("%s: got %d, %v", in, v, err)
		}
	}
	var v flexInt
	if err := json.Unmarshal([]byte(`"v2"`), &v); err == nil {
		t.Error("non-numeric version must fail")
	}
}

func TestPolicyPaths(t *testing.T) {
	if got := validatePath("ws"); got != "/api/iam/v1/workspaces/ws/policies:validate" {
		t.Error(got)
	}
	if got := attachmentPath("ws", "p 1", "a/b"); got != "/api/iam/v1/workspaces/ws/policies/p%201/attachments/a%2Fb" {
		t.Error(got)
	}
}

func TestPolicyIssues(t *testing.T) {
	got := joinIssues([]PolicyIssue{{Path: "$.statements[0]", Code: "X", Message: "bad"}, {Message: "plain"}})
	if got != "- $.statements[0]: bad (X)\n- plain" {
		t.Error(got)
	}
}

func TestCheckPolicyDocument(t *testing.T) {
	ok := `{"statements":[{"effect":"allow"}]}`
	if err := checkPolicyDocument(ok); err != nil {
		t.Fatal(err)
	}
	// A pretty-printed document is measured in its compact form.
	pretty := `{"statements":[{"sid":"` + strings.Repeat("a", 9000) + `"}]` + strings.Repeat(" ", 3000) + `}`
	if err := checkPolicyDocument(pretty); err != nil {
		t.Fatal(err)
	}
	if err := checkPolicyDocument(strings.Repeat(" ", 21000) + ok); err == nil {
		t.Fatal("huge input must fail")
	}
}
