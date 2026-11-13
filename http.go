package hq

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/SherClockHolmes/webpush-go"
)

//go:embed pages.html
var pagesHTML string

var pages = template.Must(template.New("pages").Parse(pagesHTML))

// static holds what a browser fetches without the device cookie: the push worker and the home-screen manifest.
//
//go:embed sw.js manifest.json
var static embed.FS

const (
	cookieName = "hq"
	asked      = "AskUserQuestion"
	wakePrefix = "Reply from the user, sent from their phone through hq:\n\n"
	// PostToolUse carries whole tool responses.
	hookLimit = 64 << 20
	formLimit = 1 << 20
	// A push the phone cannot take within the hour describes a card that has probably gone.
	pushTTL     = 3600
	pushTimeout = 10 * time.Second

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

// subscriber is one device's push subscription and the origin it subscribed from, which signs each push.
type subscriber struct {
	webpush.Subscription
	Origin string `json:"origin"`
}

// OneTap reports whether each option can be its own submit button.
func (h *held) OneTap() bool { return len(h.Choices) == 1 && !h.Choices[0].MultiSelect }

type server struct {
	asks         string
	token        string
	device       string
	vapidPublic  string
	vapidPrivate string

	mu      sync.Mutex
	open    []*held           // arrival order
	devices map[string]string // SHA-256 of each paired device's cookie, to its push subscription as JSON, empty until it subscribes
	code    string            // one-time pairing code; empty means pairing is closed
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /hook", s.hook)
	mux.HandleFunc("POST /answer", s.answer)
	mux.HandleFunc("POST /subscribe", s.subscribe)
	mux.HandleFunc("POST /pair", s.invite)
	mux.Handle("GET /sw.js", http.FileServerFS(static))
	mux.Handle("GET /manifest.json", http.FileServerFS(static))
	mux.HandleFunc("GET /pair", s.pair)
	mux.HandleFunc("GET /log", s.logPage)
	mux.HandleFunc("GET /{$}", s.queue)
	// The cookie is sent by any page on a sibling port or host of the same site, so only same-origin posts pass.
	return http.NewCrossOriginProtection().Handler(mux)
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
	// The body is read to its end: the server only notices a caller hanging up once nothing is left unread.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, hookLimit))
	if err != nil || json.Unmarshal(body, &event) != nil || event.Session == "" {
		http.Error(w, "bad hook payload", http.StatusBadRequest)
		return
	}
	card := func(kind, subject string) *held {
		now := time.Now().UTC()
		return &held{
			entry: entry{
				ID:      now.Format("20060102-150405-") + strings.ToLower(rand.Text()[:8]),
				Kind:    kind,
				Session: event.Session,
				Dir:     event.Dir,
				Created: now,
				Subject: subject,
			},
			tool:  event.Tool,
			input: stable(event.Tool, event.Input),
			done:  make(chan string, 1),
		}
	}
	fromSession := func(h *held) bool { return h.Session == event.Session }
	switch event.Name {
	case "PermissionRequest":
		// A card that names no tool would offer Allow for nothing the reader can judge.
		if event.Tool == "" {
			http.Error(w, "bad hook payload", http.StatusBadRequest)
			return
		}
		if event.Tool != asked {
			s.hold(w, r, card(permission, describe(event.Tool, event.Input)))
			return
		}
		var input struct {
			Questions json.RawMessage `json:"questions"`
		}
		var choices []choice
		if err := json.Unmarshal(event.Input, &input); err != nil || json.Unmarshal(input.Questions, &choices) != nil || len(choices) == 0 {
			http.Error(w, "bad questions", http.StatusBadRequest)
			return
		}
		ask := card(question, outline(choices))
		ask.Choices, ask.questions = choices, input.Questions
		s.hold(w, r, ask)
	case "Stop":
		// A finished turn has no prompt left on screen, so its cards are stale.
		s.release(fromSession)
		s.hold(w, r, card(idle, event.Message))
	case "PostToolUse", "PostToolUseFailure":
		// Claude Code leaves the held hook running when a prompt is answered at the terminal; this is the signal.
		input, settled := stable(event.Tool, event.Input), false
		s.release(func(h *held) bool {
			if settled || !fromSession(h) || h.tool != event.Tool || !reflect.DeepEqual(h.input, input) {
				return false
			}
			settled = true
			return true
		})
		w.WriteHeader(http.StatusNoContent)
	case "UserPromptSubmit", "SessionEnd":
		s.release(fromSession)
		w.WriteHeader(http.StatusNoContent)
	case "Notification":
		// Claude Code raises this once a prompt or an idle wait has sat unanswered, which is when a push is worth sending.
		s.mu.Lock()
		at, devices := slices.IndexFunc(s.open, fromSession), maps.Clone(s.devices)
		if at < 0 {
			s.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		card := s.open[at].entry
		s.mu.Unlock()
		// The push names the session and the kind only: what was asked stays off the lock screen.
		message, err := json.Marshal(map[string]string{
			"title": card.Where() + " · " + card.Kind,
			"body":  "Waiting on you.",
			"url":   "/?" + card.ID + "#" + card.ID,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// Every subscribed device is tried: one that fails does not keep the push from the rest.
		var failed string
		for hash, stored := range devices {
			if stored == "" {
				continue
			}
			var device subscriber
			if err := json.Unmarshal([]byte(stored), &device); err != nil {
				failed = "stored subscription: " + err.Error()
				continue
			}
			ctx, cancel := context.WithTimeout(r.Context(), pushTimeout)
			response, err := webpush.SendNotificationWithContext(ctx, message, &device.Subscription, &webpush.Options{
				Subscriber:      device.Origin,
				TTL:             pushTTL,
				Urgency:         webpush.UrgencyHigh,
				VAPIDPublicKey:  s.vapidPublic,
				VAPIDPrivateKey: s.vapidPrivate,
			})
			cancel()
			if err != nil {
				failed = "push: " + err.Error()
				continue
			}
			_ = response.Body.Close()
			if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone {
				// The push service has dropped this subscription; forgetting it brings that device's button back.
				s.mu.Lock()
				if s.devices[hash] == stored {
					s.devices[hash] = ""
					_ = s.save()
				}
				s.mu.Unlock()
			}
			if response.StatusCode >= http.StatusMultipleChoices {
				failed = "push service: " + response.Status
			}
		}
		if failed != "" {
			http.Error(w, failed, http.StatusBadGateway)
			return
		}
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
	if _, ok := s.paired(r); !ok {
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
	// A copy is filled in: the queue page may be rendering this card outside the lock.
	stored := ask.entry
	stored.Answer, stored.Answered, stored.By = summary(r.PostForm), time.Now().UTC(), "device"
	// The card stays open if the answer cannot be stored, so it is never lost silently.
	if err := write(s.asks, stored); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.open = slices.Delete(s.open, at, at+1)
	ask.done <- reply
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// invite opens pairing for one more device. Only a paired device may ask, and the code is shown on the queue page alone.
func (s *server) invite(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.paired(r); !ok {
		http.Error(w, "this device is not paired", http.StatusUnauthorized)
		return
	}
	s.mu.Lock()
	s.code = rand.Text()
	s.mu.Unlock()
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// pair trades the one-time code for a device cookie and closes pairing again.
func (s *server) pair(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Two empty strings compare equal, so a closed server refuses before comparing.
	if s.code == "" || subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("code")), []byte(s.code)) != 1 {
		http.Error(w, "this pairing link is not valid", http.StatusForbidden)
		return
	}
	value, previous := rand.Text()+rand.Text(), maps.Clone(s.devices)
	// A browser that pairs again replaces its old entry, so it is not notified twice.
	if sent, err := r.Cookie(cookieName); err == nil {
		delete(s.devices, digest(sent.Value))
	}
	s.devices[digest(value)] = ""
	if err := s.save(); err != nil {
		s.devices = previous
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.code = ""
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

// subscribe stores the calling device's push subscription.
func (s *server) subscribe(w http.ResponseWriter, r *http.Request) {
	hash, ok := s.paired(r)
	if !ok {
		http.Error(w, "this device is not paired", http.StatusUnauthorized)
		return
	}
	var device subscriber
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, formLimit)).Decode(&device); err != nil ||
		device.Endpoint == "" || device.Keys.Auth == "" || device.Keys.P256dh == "" || device.Origin == "" {
		http.Error(w, "bad subscription", http.StatusBadRequest)
		return
	}
	stored, err := json.Marshal(device)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.devices[hash]
	s.devices[hash] = string(stored)
	if err := s.save(); err != nil {
		s.devices[hash] = previous
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// save stores one line per paired device: its cookie hash, then its push subscription if it has one.
func (s *server) save() error {
	var lines strings.Builder
	for hash, push := range s.devices {
		lines.WriteString(hash + " " + push + "\n")
	}
	return replace(s.device, []byte(lines.String()))
}

func (s *server) queue(w http.ResponseWriter, r *http.Request) {
	hash, ok := s.paired(r)
	if !ok {
		// An installed home-screen app has no address bar, so the pairing code is typed into this form.
		render(w, http.StatusUnauthorized, "pair", nil)
		return
	}
	s.mu.Lock()
	cards := slices.Clone(s.open)
	key, code := s.vapidPublic, s.code
	if s.devices[hash] != "" {
		key = ""
	}
	s.mu.Unlock()
	slices.SortStableFunc(cards, func(a, b *held) int { return slices.Index(kinds, a.Kind) - slices.Index(kinds, b.Kind) })
	render(w, http.StatusOK, "queue", struct {
		Cards []*held
		Key   string
		Code  string
	}{cards, key, code})
}

func (s *server) logPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.paired(r); !ok {
		http.Error(w, "this device is not paired", http.StatusUnauthorized)
		return
	}
	entries, err := answered(s.asks)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	render(w, http.StatusOK, "log", entries)
}

// paired returns the hash the calling device is stored under, and whether it is paired.
func (s *server) paired(r *http.Request) (string, bool) {
	sent, err := r.Cookie(cookieName)
	if err != nil {
		return "", false
	}
	hash := digest(sent.Value)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.devices[hash]
	return hash, ok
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

func render(w http.ResponseWriter, status int, page string, data any) {
	var out bytes.Buffer
	if err := pages.ExecuteTemplate(&out, page, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// No other page may frame this one and place its own button under a tap.
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
	w.WriteHeader(status)
	_, _ = w.Write(out.Bytes())
}
