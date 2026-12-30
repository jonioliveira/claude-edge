package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const tok = "0123456789abcdef0123456789abcdef"

type rig struct {
	t         *testing.T
	b         *Bridge
	hook, dev *httptest.Server
}

func newRig(t *testing.T) *rig {
	b := NewBridge(tok, 5*time.Second, 45*time.Second)
	r := &rig{t, b, httptest.NewServer(b.HookHandler()), httptest.NewServer(b.DeviceHandler())}
	t.Cleanup(func() { r.hook.Close(); r.dev.Close() })
	return r
}

func (r *rig) call(method, path, body string) (int, map[string]any) {
	r.t.Helper()
	req, _ := http.NewRequest(method, r.dev.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer res.Body.Close()
	m := map[string]any{}
	json.NewDecoder(res.Body).Decode(&m)
	return res.StatusCode, m
}

func (r *rig) fire(ctx context.Context, body string) chan string {
	c := make(chan string, 1)
	go func() {
		req, _ := http.NewRequestWithContext(ctx, "POST", r.hook.URL+"/hook", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			c <- "ERR"
			return
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		c <- strings.TrimSpace(string(b))
	}()
	return c
}

func (r *rig) waitItem() map[string]any {
	r.t.Helper()
	for i := 0; i < 100; i++ {
		if _, m := r.call("GET", "/v1/next", ""); m["id"] != "" {
			return m
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.t.Fatal("no item")
	return nil
}

func (r *rig) get(c chan string) string {
	r.t.Helper()
	select {
	case s := <-c:
		return s
	case <-time.After(3 * time.Second):
		r.t.Fatal("hook did not return")
		return ""
	}
}

const bash = `{"hook_event_name":"PermissionRequest","cwd":"/x/factory","tool_name":"Bash","tool_input":{"command":"git push"}}`

func TestUnarmedPassesThrough(t *testing.T) {
	r := newRig(t)
	if got := r.get(r.fire(context.Background(), bash)); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestPermissionButtons(t *testing.T) {
	for choice, want := range map[string]string{"0": `"behavior":"allow"`, "1": `"behavior":"deny"`, "2": ""} {
		r := newRig(t)
		r.b.arm(time.Minute)
		c := r.fire(context.Background(), bash)
		it := r.waitItem()
		if it["title"] != "factory · Bash" || it["body"] != "git push" {
			t.Fatalf("item %v", it)
		}
		body := `{"id":"` + it["id"].(string) + `","choice":` + choice + `}`
		if code, _ := r.call("POST", "/v1/answer", body); code != 200 {
			t.Fatalf("code %d", code)
		}
		got := r.get(c)
		if (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Fatalf("choice %s: %q", choice, got)
		}
		if code, _ := r.call("POST", "/v1/answer", body); code != 409 {
			t.Fatalf("second answer: %d", code)
		}
	}
}

func TestQuestionAndStop(t *testing.T) {
	r := newRig(t)
	r.b.arm(time.Minute)
	c := r.fire(context.Background(), `{"hook_event_name":"PreToolUse","tool_name":"AskUserQuestion","tool_input":{"questions":[{"question":"A?","header":"h","options":[{"label":"X"},{"label":"Y"}]},{"question":"B?","options":[{"label":"Z"}]}]}}`)
	it := r.waitItem()
	r.call("POST", "/v1/answer", `{"id":"`+it["id"].(string)+`","choice":1}`)
	it = r.waitItem()
	r.call("POST", "/v1/voice", `{"id":"`+it["id"].(string)+`","text":"outra coisa"}`)
	got := r.get(c)
	if !strings.Contains(got, `"answers":{"A?":"Y","B?":"outra coisa"}`) || !strings.Contains(got, `"header":"h"`) {
		t.Fatal(got)
	}
	c = r.fire(context.Background(), `{"hook_event_name":"Stop","last_assistant_message":"feito"}`)
	it = r.waitItem()
	r.call("POST", "/v1/voice", `{"id":"`+it["id"].(string)+`","text":"corre os testes"}`)
	if got := r.get(c); !strings.Contains(got, `"decision":"block"`) || !strings.Contains(got, "corre os testes") {
		t.Fatal(got)
	}
}

func TestTerminalAnswerClearsQueue(t *testing.T) {
	r := newRig(t)
	r.b.arm(time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	r.fire(ctx, bash)
	r.waitItem()
	cancel()
	for i := 0; i < 100; i++ {
		if r.b.head().ID == "" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("item stayed queued")
}

func TestDisarmReleases(t *testing.T) {
	r := newRig(t)
	r.b.arm(300 * time.Millisecond)
	if got := r.get(r.fire(context.Background(), bash)); got != "" {
		t.Fatal(got)
	}
}

func TestAuth(t *testing.T) {
	r := newRig(t)
	res, _ := http.Get(r.dev.URL + "/v1/next")
	if res.StatusCode != 401 || r.b.armed() {
		t.Fatal(res.StatusCode)
	}
}

func TestVoiceApprovalIsStrict(t *testing.T) {
	it := item{Kind: permission, Options: []string{"Sim", "Não", waitLabel}}
	for text, want := range map[string]string{
		"Sim.": "yes", "ok": "yes", "Sim, mas sem o force": "unclear", "sim não": "unclear",
		"hum": "unclear", "": "unclear", "Não": "no", "Não, usa o npm": "no", "Espera": "wait",
	} {
		a, say := interpret(it, text)
		got := "no"
		switch {
		case say == "":
			got = "unclear"
		case a.wait:
			got = "wait"
		case a.yes:
			got = "yes"
		}
		if got != want {
			t.Errorf("%q: got %s want %s", text, got, want)
		}
	}
}

// Claude Code does not cancel a hook when the prompt is answered in the
// terminal, so later hooks from the same session must clear what went stale.
func TestTerminalAnswerIsClearedByLaterHooks(t *testing.T) {
	r := newRig(t)
	r.b.arm(time.Minute)
	perm := `{"hook_event_name":"PermissionRequest","session_id":"s1","tool_name":"Bash","tool_input":{"command":"git push"}}`
	c := r.fire(context.Background(), perm)
	r.waitItem()
	r.get(r.fire(context.Background(), `{"hook_event_name":"PostToolUse","session_id":"s1","tool_name":"Bash","tool_input":{"command":"other"}}`))
	if r.b.head().ID == "" {
		t.Fatal("PostToolUse for another input cleared the item")
	}
	r.get(r.fire(context.Background(), `{"hook_event_name":"PostToolUse","session_id":"s2","tool_name":"Bash","tool_input":{"command":"git push"}}`))
	if r.b.head().ID == "" {
		t.Fatal("PostToolUse from another session cleared the item")
	}
	r.get(r.fire(context.Background(), `{"hook_event_name":"PostToolUse","session_id":"s1","tool_name":"Bash","tool_input": {"command": "git push"}}`))
	if got := r.get(c); got != "" {
		t.Fatalf("stale hook got %q", got)
	}

	c = r.fire(context.Background(), perm)
	r.waitItem()
	stop := r.fire(context.Background(), `{"hook_event_name":"Stop","session_id":"s1","last_assistant_message":"x"}`)
	if got := r.get(c); got != "" {
		t.Fatalf("stale hook got %q", got)
	}
	if it := r.waitItem(); it["kind"] != "stop" {
		t.Fatalf("head is %v", it)
	}
	r.call("POST", "/v1/answer", `{"id":"`+r.b.head().ID+`","choice":1}`)
	r.get(stop)
}

func TestRemoteHookThroughTunnel(t *testing.T) {
	r := newRig(t)
	post := func(auth string) *http.Response {
		req, _ := http.NewRequest("POST", r.dev.URL+"/hook", strings.NewReader(bash))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", auth)
		req.Header.Set("X-Claude-Host", "brokkr")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res
	}
	if res := post("Bearer " + tok); res.StatusCode != 401 {
		t.Fatalf("hook token unset: %d", res.StatusCode)
	}
	r.b.hookToken = strings.Repeat("h", 32)
	if res := post("Bearer " + tok); res.StatusCode != 401 {
		t.Fatalf("edge token on /hook: %d", res.StatusCode)
	}
	if code, _ := r.call("GET", "/v1/next", ""); code != 200 {
		t.Fatalf("edge still works: %d", code)
	}
	r.b.arm(time.Minute)
	done := make(chan *http.Response, 1)
	go func() { done <- post("Bearer " + r.b.hookToken) }()
	it := r.waitItem()
	if it["title"] != "brokkr/factory · Bash" {
		t.Fatalf("title %v", it["title"])
	}
	r.call("POST", "/v1/answer", `{"id":"`+it["id"].(string)+`","choice":0}`)
	if res := <-done; res.StatusCode != 200 {
		t.Fatalf("remote hook: %d", res.StatusCode)
	}
}

func TestHookHardening(t *testing.T) {
	r := newRig(t)
	// DNS rebinding: right address, foreign Host.
	req, _ := http.NewRequest("POST", r.hook.URL+"/hook", strings.NewReader(bash))
	req.Header.Set("Content-Type", "application/json")
	req.Host = "evil.example:8790"
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 403 {
		t.Fatalf("rebinding: %v %v", err, res)
	}
	// Edit shows the new text, not just the path; a local X-Claude-Host is ignored.
	r.b.arm(time.Minute)
	req, _ = http.NewRequest("POST", r.hook.URL+"/hook", strings.NewReader(`{"hook_event_name":"PermissionRequest","cwd":"/x/a@b","tool_name":"Edit","tool_input":{"file_path":"/x/f","new_string":"rm -rf"}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Claude-Host", "fake")
	go http.DefaultClient.Do(req)
	it := r.waitItem()
	if it["title"] != "a@b · Edit" || !strings.Contains(it["body"].(string), "rm -rf") {
		t.Fatalf("item %v", it)
	}
	r.call("POST", "/v1/answer", `{"id":"`+it["id"].(string)+`","choice":2}`)
	// A remote hook without a name still shows as remote.
	r.b.hookToken = strings.Repeat("h", 32)
	req, _ = http.NewRequest("POST", r.dev.URL+"/hook", strings.NewReader(bash))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.b.hookToken)
	req.Header.Set("X-Claude-Host", " / ")
	go http.DefaultClient.Do(req)
	if it = r.waitItem(); it["title"] != "remoto/factory · Bash" {
		t.Fatalf("remote title %v", it["title"])
	}
	r.call("POST", "/v1/answer", `{"id":"`+it["id"].(string)+`","choice":2}`)
}

func TestClipCapsLines(t *testing.T) {
	body, cut := clip("a\n\n\n\n\n\n\n\n\n\n\n\n\n\nb\nc\nd\ne\nf\ng\nh\ni\nj\nk\nl")
	if !cut || strings.Count(body, "\n") != maxLines {
		t.Fatalf("cut=%v %q", cut, body)
	}
	if body, cut := clip("a" + strings.Repeat(" ", 500) + "b\u2028c\rd"); body != "a b\nc\nd\n[alterado]" || !cut {
		t.Fatalf("whitespace: %q %v", body, cut)
	}
	for _, inv := range []string{"\u200b", "\u2800", "\ufe0f", "\U000e0100", "\u034f"} {
		if body, cut := clip("rm" + inv + " -rf"); body != "rm¿ -rf\n[alterado]" || !cut {
			t.Fatalf("invisible %q: %q %v", inv, body, cut)
		}
	}
	if body, cut := clip("ação\nok"); cut || body != "ação\nok" {
		t.Fatalf("plain text marked: %q", body)
	}
	if _, cut := clip("a\nb"); cut {
		t.Fatal("short body marked cut")
	}
}
