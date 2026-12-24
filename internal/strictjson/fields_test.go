package strictjson

import "testing"

func TestValid(t *testing.T) {
	for _, s := range []string{
		`{"type":"result","is_error":true,"is_error":false}`,
		`{"item":{"status":"failed","Status":"completed"}}`,
		`{"type":"error","\u0074ype":"result"}`,
		`{"result":"yes"} false`,
		`{"content":[{"x":1,"x":2}]}`,
		`{"ſtatus":"completed"}`,
		`{"partial":`,
	} {
		if Valid([]byte(s)) {
			t.Errorf("accepted %s", s)
		}
	}
	if !Valid([]byte(`{"messages":[{"text":"δοκιμή"},{"text":"🥳"}],"is_error":false}`)) {
		t.Fatal("rejected valid unicode content or fields in separate objects")
	}
}
