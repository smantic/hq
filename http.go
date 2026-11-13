package hq

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
)

//go:embed pages.html
var pagesHTML string

var pages = template.Must(template.New("pages").Parse(pagesHTML))

const (
	cookieName = "hq"
	asked      = "AskUserQuestion"
	wakePrefix = "Reply from the user, sent from their phone through hq:\n\n"
	// PostToolUse carries whole tool responses.
	hookLimit = 64 << 20
	formLimit = 1 << 20

	permission = "permission"
	question   = "question"
	idle       = "idle"
)

// kinds is the queue order.
var kinds = []string{permission, question, idle}

// choice is one question of an AskUserQuestion call.
type choice struct {
	Question    string   `json:"question"`
	Options     []option `json:"options"`
	MultiSelect bool     `json:"multiSelect"`
}

type option struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

// held is an open ask: a hook request waiting for the phone or the session to settle it.
type held struct {
	entry
	Choices []choice
	tool    string
	// input is the part of tool_input that is unchanged once the prompt is settled.
	input any
	// questions goes back to the session unchanged, next to the answers.
	questions json.RawMessage
	// done receives the reply when the phone answers and is closed when the session settles the ask itself.
	done chan string
}

// OneTap reports whether each option can be its own submit button.
func (h *held) OneTap() bool { return len(h.Choices) == 1 && !h.Choices[0].MultiSelect }

type server struct {
	asks   string
	token  string
	device string

	mu   sync.Mutex
	open []*held // arrival order
	hash string  // SHA-256 of the paired device's cookie
	code string  // one-time pairing code, empty once a device is paired
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /hook", s.hook)
	mux.HandleFunc("POST /answer", s.answer)
	mux.HandleFunc("GET /pair", s.pair)
	mux.HandleFunc("GET /log", s.logPage)
	mux.HandleFunc("GET /{$}", s.queue)
	return mux
}

// hook takes every event the plugin forwards. Prompts and stops are held open; the rest settle held asks.
func (s *server) hook(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.token)) != 1 {
		http.Error(w, "bad token", http.StatusUnauthorized)
		return
	}
	var event struct {
		Name    string          `json:"hook_event_name"`
		Session string          `json:"session_id"`
		Dir     string          `json:"cwd"`
		Tool    string          `json:"tool_name"`
		Input   json.RawMessage `json:"tool_input"`
		Message string          `json:"last_assistant_message"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, hookLimit)).Decode(&event); err != nil || event.Session == "" {
		http.Error(w, "bad hook payload", http.StatusBadRequest)
		return
	}
	now := time.Now().UTC()
	ask := &held{
		entry: entry{
			ID:      now.Format("20060102-150405-") + strings.ToLower(rand.Text()[:8]),
			Kind:    permission,
			Session: event.Session,
			Dir:     event.Dir,
			Created: now,
			Subject: describe(event.Tool, event.Input),
		},
		tool:  event.Tool,
		input: stable(event.Tool, event.Input),
		done:  make(chan string, 1),
	}
	fromSession := func(h *held) bool { return h.Session == event.Session }
	switch event.Name {
	case "PermissionRequest":
		if event.Tool == asked {
			var input struct {
				Questions json.RawMessage `json:"questions"`
			}
			if err := json.Unmarshal(event.Input, &input); err != nil || json.Unmarshal(input.Questions, &ask.Choices) != nil || len(ask.Choices) == 0 {
				http.Error(w, "bad questions", http.StatusBadRequest)
				return
			}
			ask.Kind, ask.questions, ask.Subject = question, input.Questions, outline(ask.Choices)
		}
		s.hold(w, r, ask)
	case "Stop":
		// A finished turn has no prompt left on screen, so its cards are stale.
		s.release(fromSession)
		ask.Kind, ask.Subject = idle, event.Message
		s.hold(w, r, ask)
	case "PostToolUse", "PostToolUseFailure":
		// Claude Code leaves the held hook running when a prompt is answered at the terminal; this is the signal.
		settled := false
		s.release(func(h *held) bool {
			if settled || !fromSession(h) || h.tool != event.Tool || !reflect.DeepEqual(h.input, ask.input) {
				return false
			}
			settled = true
			return true
		})
		w.WriteHeader(http.StatusNoContent)
	case "UserPromptSubmit", "SessionEnd":
		s.release(fromSession)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "unknown hook event", http.StatusBadRequest)
	}
}

// hold keeps the hook request open until the ask is answered, released, or the caller gives up.
func (s *server) hold(w http.ResponseWriter, r *http.Request, ask *held) {
	s.mu.Lock()
	s.open = append(s.open, ask)
	s.mu.Unlock()
	select {
	case reply, answered := <-ask.done:
		if !answered {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte(reply))
	case <-r.Context().Done():
		s.release(func(h *held) bool { return h == ask })
	}
}

// release drops every open ask that matches and ends its hook request with no decision.
func (s *server) release(match func(*held) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.open = slices.DeleteFunc(s.open, func(h *held) bool {
		if !match(h) {
			return false
		}
		close(h.done)
		return true
	})
}

// answer records the phone's answer and hands it to the waiting hook request.
func (s *server) answer(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) {
		http.Error(w, "this device is not paired", http.StatusUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, formLimit)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	id := r.PostForm.Get("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	at := slices.IndexFunc(s.open, func(h *held) bool { return h.ID == id })
	if at < 0 {
		// A repeated tap gets the same result; a different answer learns the card is closed.
		if prior, err := load(s.asks, id); err == nil && prior.Answer == summary(r.PostForm) {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		http.Error(w, "this card is already settled", http.StatusConflict)
		return
	}
	ask := s.open[at]
	reply, err := ask.reply(r.PostForm)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ask.Answer, ask.Answered, ask.By = summary(r.PostForm), time.Now().UTC(), "phone"
	// The card stays open if the answer cannot be stored, so it is never lost silently.
	if err := write(s.asks, ask.entry); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.open = slices.Delete(s.open, at, at+1)
	ask.done <- reply
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// pair trades the one-time code printed at start for the device cookie.
func (s *server) pair(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.code == "" || subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("code")), []byte(s.code)) != 1 {
		http.Error(w, "this pairing link is not valid", http.StatusForbidden)
		return
	}
	value := rand.Text() + rand.Text()
	hash := digest(value)
	if err := os.WriteFile(s.device, []byte(hash+"\n"), 0o600); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.hash, s.code = hash, ""
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    value,
		Path:     "/",
		MaxAge:   10 * 365 * 24 * 60 * 60,
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *server) queue(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) {
		http.Error(w, "this device is not paired", http.StatusUnauthorized)
		return
	}
	s.mu.Lock()
	cards := slices.Clone(s.open)
	s.mu.Unlock()
	slices.SortStableFunc(cards, func(a, b *held) int { return slices.Index(kinds, a.Kind) - slices.Index(kinds, b.Kind) })
	render(w, "queue", cards)
}

func (s *server) logPage(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) {
		http.Error(w, "this device is not paired", http.StatusUnauthorized)
		return
	}
	entries, err := answered(s.asks)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	render(w, "log", entries)
}

func (s *server) paired(r *http.Request) bool {
	sent, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hash != "" && subtle.ConstantTimeCompare([]byte(digest(sent.Value)), []byte(s.hash)) == 1
}

// reply validates the phone's form for this ask and builds what the waiting hook receives.
func (h *held) reply(form url.Values) (string, error) {
	switch h.Kind {
	case idle:
		if summary(form) == "" {
			return "", errors.New("the reply is empty")
		}
		return wakePrefix + summary(form), nil
	case permission:
		switch form.Get("answer") {
		case "allow":
			return decision(map[string]any{"behavior": "allow"})
		case "deny":
			return decision(map[string]any{"behavior": "deny", "message": "Denied by the user from the hq command center."})
		}
		return "", errors.New("the answer must be allow or deny")
	}
	answers := map[string]string{}
	for i, c := range h.Choices {
		if strings.TrimSpace(form.Get(field(i)+"other")) == "" {
			labels := form[field(i)]
			if len(labels) == 0 || len(labels) > 1 && !c.MultiSelect {
				return "", fmt.Errorf("choose an answer for %q", c.Question)
			}
			for _, label := range labels {
				if !slices.ContainsFunc(c.Options, func(o option) bool { return o.Label == label }) {
					return "", fmt.Errorf("%q is not an option for %q", label, c.Question)
				}
			}
		}
		answers[c.Question] = picked(form, i)
	}
	return decision(map[string]any{
		"behavior":     "allow",
		"updatedInput": map[string]any{"questions": h.questions, "answers": answers},
	})
}

// decision wraps a permission decision in the envelope a PermissionRequest hook must print.
func decision(body map[string]any) (string, error) {
	out, err := json.Marshal(map[string]any{
		"hookSpecificOutput": map[string]any{"hookEventName": "PermissionRequest", "decision": body},
	})
	if err != nil {
		return "", fmt.Errorf("encode decision: %w", err)
	}
	return string(out), nil
}

func field(i int) string { return fmt.Sprintf("q%d", i) }

// picked is the answer to question i: the typed text, or the chosen labels joined the way Claude Code expects.
func picked(form url.Values, i int) string {
	if other := strings.TrimSpace(form.Get(field(i) + "other")); other != "" {
		return other
	}
	return strings.Join(form[field(i)], ", ")
}

// summary is the phone's answer as one line, built from the form alone so a repeated tap compares equal.
func summary(form url.Values) string {
	if form.Has("answer") {
		return form.Get("answer")
	}
	if form.Has("reply") {
		return strings.TrimSpace(form.Get("reply"))
	}
	var answers []string
	for i := 0; form.Has(field(i)) || form.Has(field(i)+"other"); i++ {
		answers = append(answers, picked(form, i))
	}
	return strings.Join(answers, "; ")
}

// describe renders a tool call for a card. A shell command leads; every other field follows, so nothing approved is hidden.
func describe(tool string, input json.RawMessage) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(input, &fields) != nil {
		return strings.TrimSpace(tool + "\n" + string(input))
	}
	text := tool
	var command, description string
	if json.Unmarshal(fields["command"], &command) == nil && command != "" {
		delete(fields, "command")
		text += ": " + command
		if json.Unmarshal(fields["description"], &description) == nil && description != "" {
			delete(fields, "description")
			text += "\n" + description
		}
	}
	if len(fields) == 0 {
		return text
	}
	var rest bytes.Buffer
	encoder := json.NewEncoder(&rest)
	// The card is escaped when rendered; escaping here as well would show \u003c in place of <.
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if encoder.Encode(fields) != nil {
		return text + "\n" + string(input)
	}
	return text + "\n" + strings.TrimSpace(rest.String())
}

// outline renders questions and their options as text for the log.
func outline(choices []choice) string {
	var text strings.Builder
	for _, c := range choices {
		text.WriteString(c.Question + "\n")
		for _, option := range c.Options {
			text.WriteString("- " + option.Label + "\n")
		}
	}
	return strings.TrimSpace(text.String())
}

// stable reduces a tool input to what PostToolUse repeats unchanged: a settled question gains an answers field.
func stable(tool string, raw json.RawMessage) any {
	var input any
	_ = json.Unmarshal(raw, &input)
	if fields, isObject := input.(map[string]any); isObject && tool == asked {
		return fields["questions"]
	}
	return input
}

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func render(w http.ResponseWriter, page string, data any) {
	var out bytes.Buffer
	if err := pages.ExecuteTemplate(&out, page, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(out.Bytes())
}
