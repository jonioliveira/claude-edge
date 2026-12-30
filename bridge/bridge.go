package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const maxBody = 600 // runes sent to the Edge
const maxLines = 10

const waitLabel = "Espera"

type kind string

const (
	permission kind = "permission"
	question   kind = "question"
	stopped    kind = "stop"
)

// item is one thing waiting for an answer.
type item struct {
	ID      string   `json:"id"`
	Kind    kind     `json:"kind"`
	Title   string   `json:"title"`
	Body    string   `json:"body"`
	Options []string `json:"options"` // the last one is always waitLabel
	Pending int      `json:"pending"`

	reply   chan answer // buffered, written at most once
	session string
	key     string // tool and input, to match the PostToolUse of a permission
}

// answer is what the person decided. wait hands the decision back to the terminal.
type answer struct {
	wait bool
	yes  bool
	text string
}

type Bridge struct {
	token string
	// hookToken lets other machines post hooks through the tunnel; empty turns that off.
	hookToken string
	hold      time.Duration
	idle      time.Duration

	mu         sync.Mutex
	queue      []*item
	armedUntil time.Time
}

func NewBridge(token string, hold, idle time.Duration) *Bridge {
	return &Bridge{token: token, hold: hold, idle: idle}
}

func (b *Bridge) arm(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if t := time.Now().Add(d); t.After(b.armedUntil) {
		b.armedUntil = t
	}
}

func (b *Bridge) armed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return time.Now().Before(b.armedUntil)
}

// ask queues it and blocks until answered, abandoned, timed out or disarmed.
func (b *Bridge) ask(ctx context.Context, it *item) answer {
	if !b.armed() {
		return answer{wait: true}
	}
	raw := make([]byte, 8)
	rand.Read(raw)
	it.ID = hex.EncodeToString(raw)
	it.reply = make(chan answer, 1)

	b.mu.Lock()
	b.queue = append(b.queue, it)
	b.mu.Unlock()
	log.Printf("%s %s: na fila (%s)", it.ID, it.Kind, it.Title)

	ctx, cancel := context.WithTimeout(ctx, b.hold)
	defer cancel()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case a := <-it.reply:
			log.Printf("%s: respondido wait=%v yes=%v texto=%d", it.ID, a.wait, a.yes, len(a.text))
			return a
		case <-ctx.Done():
			log.Printf("%s: %v", it.ID, context.Cause(ctx))
		case <-tick.C:
			if b.armed() {
				continue
			}
			log.Printf("%s: desarmado", it.ID)
		}
		if b.take(it.ID) == nil {
			return <-it.reply // answered at the same instant
		}
		return answer{wait: true}
	}
}

// take removes an item; whoever gets it non-nil owns the reply.
func (b *Bridge) take(id string) *item {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, it := range b.queue {
		if it.ID == id {
			b.queue = append(b.queue[:i], b.queue[i+1:]...)
			return it
		}
	}
	return nil
}

// drop releases a session's items back to the terminal: all of them, or only
// those with key. Claude Code leaves a hook running after the prompt is
// answered in the terminal, so the hook's own end tells us nothing.
func (b *Bridge) drop(session, key string) {
	if session == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	kept := b.queue[:0]
	for _, it := range b.queue {
		if it.session == session && (key == "" || it.key == key) {
			log.Printf("%s: resolvido no terminal", it.ID)
			it.reply <- answer{wait: true}
			continue
		}
		kept = append(kept, it)
	}
	b.queue = kept
}

func (b *Bridge) find(id string) (item, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, it := range b.queue {
		if it.ID == id {
			return *it, true
		}
	}
	return item{}, false
}

func (b *Bridge) head() item {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.queue) == 0 {
		return item{Options: []string{}}
	}
	it := *b.queue[0]
	it.Pending = len(b.queue)
	return it
}

// ---- Claude Code side (loopback only) ----

type hookInput struct {
	Event       string          `json:"hook_event_name"`
	Session     string          `json:"session_id"`
	Cwd         string          `json:"cwd"`
	Tool        string          `json:"tool_name"`
	ToolInput   json.RawMessage `json:"tool_input"`
	LastMessage string          `json:"last_assistant_message"`
	host        string          // from X-Claude-Host, set by the hooks on each machine
}

type askInput struct {
	Questions []struct {
		Question string `json:"question"`
		Options  []struct {
			Label string `json:"label"`
		} `json:"options"`
	} `json:"questions"`
}

// HookHandler serves the loopback listener. Checking Host stops DNS rebinding: a web page
// whose name resolves to 127.0.0.1 would otherwise be same-origin and skip the CORS preflight.
func (b *Bridge) HookHandler() http.Handler {
	mux := b.hookMux()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h, _, _ := strings.Cut(r.Host, ":"); h != "127.0.0.1" && h != "localhost" {
			http.Error(w, "loopback only", http.StatusForbidden)
			return
		}
		r.Header.Del("X-Claude-Host") // local requests are this machine
		mux.ServeHTTP(w, r)
	})
}

func (b *Bridge) hookMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /hook", b.hook)
	return mux
}

func (b *Bridge) hook(w http.ResponseWriter, r *http.Request) {
	// Requiring JSON keeps web pages from posting here without a CORS preflight.
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "json only", http.StatusUnsupportedMediaType)
		return
	}
	var in hookInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&in); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	in.host = short(r.Header.Get("X-Claude-Host"))
	log.Printf("hook %s %s %s armado=%v", in.Event, in.Tool, in.host, b.armed())
	switch in.Event {
	case "Stop":
		b.drop(in.Session, "")
	case "PostToolUse":
		b.drop(in.Session, toolKey(in))
		w.WriteHeader(http.StatusOK)
		return
	}
	var out any
	switch {
	case in.Event == "PermissionRequest" && in.Tool != "AskUserQuestion":
		out = b.onPermission(r.Context(), in)
	case in.Event == "PreToolUse" && in.Tool == "AskUserQuestion":
		out = b.onQuestion(r.Context(), in)
	case in.Event == "Stop":
		out = b.onStop(r.Context(), in)
	}
	if out == nil {
		w.WriteHeader(http.StatusOK) // empty body: no decision, normal flow
		return
	}
	writeJSON(w, http.StatusOK, out)
}

type obj = map[string]any

func (b *Bridge) onPermission(ctx context.Context, in hookInput) any {
	body, cut := clip(describe(in))
	yes := "Sim"
	if cut {
		yes = "Sim (texto cortado)"
	}
	a := b.ask(ctx, &item{
		Kind:    permission,
		Title:   project(in) + " · " + in.Tool,
		Body:    body,
		Options: []string{yes, "Não", waitLabel},
		session: in.Session,
		key:     toolKey(in),
	})
	if a.wait {
		return nil
	}
	decision := obj{"behavior": "allow"}
	if !a.yes {
		msg := a.text
		if msg == "" {
			msg = "O utilizador recusou a partir do Edge."
		}
		decision = obj{"behavior": "deny", "message": msg}
	} else if in.Tool == "ExitPlanMode" {
		decision["updatedInput"] = in.ToolInput // required for this tool
	}
	return obj{"hookSpecificOutput": obj{"hookEventName": "PermissionRequest", "decision": decision}}
}

func (b *Bridge) onQuestion(ctx context.Context, in hookInput) any {
	var q askInput
	var updated obj
	if json.Unmarshal(in.ToolInput, &q) != nil || json.Unmarshal(in.ToolInput, &updated) != nil || len(q.Questions) == 0 {
		return nil
	}
	answers := obj{}
	for _, qu := range q.Questions {
		var opts []string
		for _, o := range qu.Options {
			opts = append(opts, o.Label)
		}
		body, _ := clip(qu.Question)
		a := b.ask(ctx, &item{Kind: question, Title: project(in) + " · pergunta", Body: body, Options: append(opts, waitLabel), session: in.Session})
		if a.wait {
			return nil
		}
		answers[qu.Question] = a.text
	}
	updated["answers"] = answers
	return obj{"hookSpecificOutput": obj{
		"hookEventName": "PreToolUse", "permissionDecision": "allow", "updatedInput": updated,
	}}
}

func (b *Bridge) onStop(ctx context.Context, in hookInput) any {
	body, _ := clip(in.LastMessage)
	a := b.ask(ctx, &item{Kind: stopped, Title: project(in) + " · parou", Body: body, Options: []string{"Continua", waitLabel}, session: in.Session})
	if a.wait {
		return nil
	}
	return obj{"decision": "block", "reason": "Resposta do utilizador (a partir do Edge ou por voz): " + a.text}
}

// toolKey ignores JSON formatting: re-encoding a map sorts its keys.
func toolKey(in hookInput) string {
	var v any
	if json.Unmarshal(in.ToolInput, &v) != nil {
		return in.Tool + "\x00" + string(in.ToolInput)
	}
	norm, _ := json.Marshal(v)
	return in.Tool + "\x00" + string(norm)
}

// safeRune drops '/' and control characters so a name cannot fake the host prefix.
func safeRune(r rune) rune {
	if r == '/' || r < ' ' || r == 0x7f {
		return -1
	}
	return r
}

func short(s string) string {
	r := []rune(strings.Join(strings.Fields(strings.Map(safeRune, s)), " "))
	return string(r[:min(len(r), 20)])
}

// project puts the machine first: the Edge truncates titles at the end.
func project(in hookInput) string {
	name := "claude"
	if p := short(filepath.Base(in.Cwd)); in.Cwd != "" && p != "" {
		name = p
	}
	if in.host != "" {
		name = in.host + "/" + name
	}
	return name
}

// describe picks what matters for the decision out of the tool input.
func describe(in hookInput) string {
	var m map[string]any
	if json.Unmarshal(in.ToolInput, &m) != nil {
		return string(in.ToolInput)
	}
	// The main field first, then every other field: approving must not hide arguments.
	for _, k := range []string{"command", "file_path", "url", "plan"} {
		if s, ok := m[k].(string); ok && s != "" {
			delete(m, k)
			if len(m) == 0 {
				return s
			}
			rest, _ := json.Marshal(m)
			return s + "\n" + string(rest)
		}
	}
	return string(in.ToolInput)
}

// visible turns characters that may draw nothing into '¿', so they cannot hide text.
// An allowlist: only graphic runes and ASCII blanks pass.
func visible(r rune) rune {
	switch {
	case r == '\t' || r == ' ':
		return r
	case !unicode.IsGraphic(r), unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector),
		r == 0x2800, r == 0x3164, r == 0x115F, r == 0x1160, r == 0xFFA0, r == 0x17B4, r == 0x17B5:
		return '¿'
	}
	return r
}

// clip also caps lines: the Edge drops what does not fit without saying so,
// and blank lines could push an argument off the screen.
func clip(s string) (string, bool) {
	var lines []string
	breaks := strings.NewReplacer("\r\n", "\n", "\r", "\n", "\v", "\n", "\f", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n")
	for _, l := range strings.Split(breaks.Replace(s), "\n") {
		// Collapsing spaces keeps padding from pushing text off the screen.
		if c := strings.Join(strings.Fields(strings.Map(visible, l)), " "); c != "" {
			lines = append(lines, c)
		}
	}
	// Anything shown that is not the original counts as cut, and says so in the
	// body, so the voice path hears it too.
	altered := strings.Join(lines, "\n") != strings.TrimSpace(s)
	more := len(lines) > maxLines
	if more {
		lines = lines[:maxLines]
	}
	r := []rune(strings.Join(lines, "\n"))
	if len(r) > maxBody {
		return fmt.Sprintf("%s… [+%d]", string(r[:maxBody]), len(r)-maxBody), true
	}
	if more {
		return string(r) + "\n… [+linhas]", true
	}
	if altered {
		return string(r) + "\n[alterado]", true
	}
	return string(r), false
}

// ---- Edge and phone side (behind the tunnel, bearer token) ----

func (b *Bridge) DeviceHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/next", func(w http.ResponseWriter, r *http.Request) {
		b.arm(b.idle)
		writeJSON(w, http.StatusOK, b.head())
	})
	mux.HandleFunc("POST /v1/answer", b.answerByIndex)
	mux.HandleFunc("GET /v1/voice", func(w http.ResponseWriter, r *http.Request) {
		b.arm(2 * time.Minute)
		it := b.head()
		writeJSON(w, http.StatusOK, obj{"id": it.ID, "say": spoken(it)})
	})
	mux.HandleFunc("POST /v1/voice", b.answerByVoice)
	mux.HandleFunc("POST /v1/arm", func(w http.ResponseWriter, r *http.Request) {
		m, err := strconv.Atoi(r.URL.Query().Get("minutes"))
		if err != nil || m < 1 || m > 480 {
			http.Error(w, "minutes: 1-480", http.StatusBadRequest)
			return
		}
		b.arm(time.Duration(m) * time.Minute)
		writeJSON(w, http.StatusOK, obj{"say": "Armado."})
	})
	want := []byte("Bearer " + b.token)
	hooks := b.hookMux()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Hooks from other machines carry their own token: a leaked one cannot read or answer the queue.
		if r.URL.Path == "/hook" {
			if b.hookToken == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+b.hookToken)) != 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			// A remote request always shows as remote, even when the name sanitises to nothing.
			if short(r.Header.Get("X-Claude-Host")) == "" {
				r.Header.Set("X-Claude-Host", "remoto")
			}
			hooks.ServeHTTP(w, r)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		mux.ServeHTTP(w, r)
	})
}

func (b *Bridge) answerByIndex(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID     string `json:"id"`
		Choice *int   `json:"choice"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.Choice == nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	it, ok := b.find(in.ID)
	if !ok {
		writeJSON(w, http.StatusConflict, obj{"ok": false})
		return
	}
	i := *in.Choice
	if i < 0 || i >= len(it.Options) {
		http.Error(w, "bad choice", http.StatusBadRequest)
		return
	}
	a := answer{text: it.Options[i], wait: i == len(it.Options)-1}
	if it.Kind == permission {
		a = answer{yes: i == 0, wait: a.wait}
	}
	b.finish(w, in.ID, a, "")
}

func (b *Bridge) answerByVoice(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	it, ok := b.find(in.ID)
	if !ok {
		writeJSON(w, http.StatusConflict, obj{"ok": false, "say": "Esse pedido já não está à espera."})
		return
	}
	a, say := interpret(it, in.Text)
	if say == "" {
		writeJSON(w, http.StatusOK, obj{"ok": false, "say": "Não percebi. Diz sim, não ou espera."})
		return
	}
	b.finish(w, in.ID, a, say)
}

func (b *Bridge) finish(w http.ResponseWriter, id string, a answer, say string) {
	it := b.take(id)
	if it == nil {
		writeJSON(w, http.StatusConflict, obj{"ok": false, "say": "Esse pedido já não está à espera."})
		return
	}
	it.reply <- a
	writeJSON(w, http.StatusOK, obj{"ok": true, "say": say})
}

var (
	yesWords  = words("sim", "aprova", "aprovado", "autoriza", "autorizo", "yes", "ok", "okay", "podes", "sim podes", "sim aprova", "sim sim")
	waitWords = words("espera", "aguarda", "deixa estar", "depois", "wait")
)

func words(ws ...string) map[string]bool {
	m := map[string]bool{}
	for _, w := range ws {
		m[w] = true
	}
	return m
}

func normal(s string) string {
	s = strings.ToLower(s)
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(".,!?;:", r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// interpret returns an empty say when the text is not clear enough to act on.
// A permission is approved only by an exact phrase: "sim, mas..." is not a yes.
func interpret(it item, text string) (answer, string) {
	n := normal(text)
	if n == "" {
		return answer{}, ""
	}
	if waitWords[n] {
		return answer{wait: true}, "Fica à espera no terminal."
	}
	switch it.Kind {
	case permission:
		if yesWords[n] {
			return answer{yes: true}, "Aprovado."
		}
		first := strings.Fields(n)[0]
		if first == "não" || first == "nao" || first == "no" {
			a := answer{}
			if n != first {
				a.text = "O utilizador recusou e disse: " + text
			}
			return a, "Recusado."
		}
		return answer{}, ""
	case question:
		opts := it.Options[:len(it.Options)-1]
		numbers := []string{"um", "dois", "três", "quatro"}
		for i, o := range opts {
			num := strconv.Itoa(i + 1)
			spelled := i < len(numbers) && (n == numbers[i] || n == "opção "+numbers[i])
			if n == normal(o) || n == num || n == "opção "+num || spelled {
				return answer{text: o}, "Escolhido: " + o + "."
			}
		}
		return answer{text: text}, "Respondido."
	default:
		return answer{text: text}, "Enviado."
	}
}

func spoken(it item) string {
	switch it.Kind {
	case permission:
		return it.Title + ". Pede autorização para: " + it.Body + ". Sim, não ou espera?"
	case question:
		var sb strings.Builder
		sb.WriteString(it.Body)
		for i, o := range it.Options[:len(it.Options)-1] {
			fmt.Fprintf(&sb, " %d: %s.", i+1, o)
		}
		return sb.String()
	case stopped:
		return it.Title + ". " + it.Body + ". O que faço a seguir?"
	}
	return "Não há nada à espera."
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
