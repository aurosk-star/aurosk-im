package imapi

import (
	"encoding/json"
	"testing"
)

func TestFlexUIDUnmarshalJSON(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    FlexUID
		wantErr bool
	}{
		{name: "number", raw: "123", want: "123"},
		{name: "negative number", raw: "-5", want: "-5"},
		{name: "string", raw: `"123"`, want: "123"},
		{name: "non numeric string", raw: `"user-abc"`, want: "user-abc"},
		{name: "null", raw: "null", want: ""},
		{name: "empty string", raw: `""`, want: ""},
		{name: "object", raw: `{"a":1}`, wantErr: true},
		{name: "bool", raw: "true", wantErr: true},
		{name: "array", raw: `[1]`, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var f FlexUID
			err := json.Unmarshal([]byte(tc.raw), &f)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %s", tc.raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if f != tc.want {
				t.Fatalf("got %q want %q", f, tc.want)
			}
		})
	}
}

func TestFlexUIDMarshalJSON(t *testing.T) {
	cases := []struct {
		uid  FlexUID
		want string
	}{
		{uid: "123", want: "123"},
		{uid: "-5", want: "-5"},
		{uid: "0", want: "0"},
		{uid: "user-abc", want: `"user-abc"`},
		{uid: "system", want: `"system"`},
		{uid: "", want: `""`},
		{uid: "007", want: `"007"`},
		{uid: "+1", want: `"+1"`},
	}
	for _, tc := range cases {
		got, err := json.Marshal(tc.uid)
		if err != nil {
			t.Fatalf("marshal %q: %v", tc.uid, err)
		}
		if string(got) != tc.want {
			t.Fatalf("marshal %q = %s, want %s", tc.uid, string(got), tc.want)
		}
	}
	if FlexUID("abc").String() != "abc" {
		t.Fatalf("String() mismatch")
	}
	// 结构体中的 FlexUID 字段保持数字/字符串自适应。
	type wrapper struct {
		PeerID FlexUID `json:"peer_id"`
	}
	raw, err := json.Marshal(wrapper{PeerID: "2"})
	if err != nil || string(raw) != `{"peer_id":2}` {
		t.Fatalf("wrapper marshal: %s err=%v", raw, err)
	}
	var decoded wrapper
	if err := json.Unmarshal([]byte(`{"peer_id":"2"}`), &decoded); err != nil || decoded.PeerID != "2" {
		t.Fatalf("wrapper unmarshal: %+v err=%v", decoded, err)
	}
}

func TestMarshalFrame(t *testing.T) {
	frame, err := MarshalFrame(WSTypeMessage, map[string]any{"content": "你好"})
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	var msg WSMessage
	if err := json.Unmarshal(frame, &msg); err != nil {
		t.Fatalf("unmarshal frame: %v", err)
	}
	if msg.Type != WSTypeMessage {
		t.Fatalf("unexpected type: %s", msg.Type)
	}
	var payload map[string]any
	if err := json.Unmarshal(msg.Payload, &payload); err != nil || payload["content"] != "你好" {
		t.Fatalf("unexpected payload: %s err=%v", msg.Payload, err)
	}
	// json.RawMessage 原样透传。
	raw, err := MarshalFrame(WSTypeNotif, json.RawMessage(`{"type":"like","id":7}`))
	if err != nil {
		t.Fatalf("marshal raw frame: %v", err)
	}
	if err := json.Unmarshal(raw, &msg); err != nil || string(msg.Payload) != `{"type":"like","id":7}` {
		t.Fatalf("raw payload not preserved: %s err=%v", msg.Payload, err)
	}
	// 不可序列化负载返回错误。
	if _, err := MarshalFrame(WSTypeError, make(chan int)); err == nil {
		t.Fatalf("expected marshal error for channel payload")
	}
}
