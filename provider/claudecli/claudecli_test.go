package claudecli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/igorrius/ganglion/provider"
	"github.com/igorrius/ganglion/router"
)

// The test binary doubles as a fake claude: FAKE_CLAUDE selects what it
// does, FAKE_CLAUDE_RECORD names a file it appends to.
func TestMain(m *testing.M) {
	if mode := os.Getenv("FAKE_CLAUDE"); mode != "" {
		os.Exit(fakeClaude(mode))
	}
	os.Exit(m.Run())
}

func record(line string) {
	f, err := os.OpenFile(os.Getenv("FAKE_CLAUDE_RECORD"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_, _ = f.WriteString(line + "\n")
}

func fakeClaude(mode string) int {
	stdin, _ := io.ReadAll(os.Stdin)
	switch mode {
	case "ok":
		system, mode := "", ""
		if i := slices.Index(os.Args, "--system-prompt-file"); i > 0 && i+1 < len(os.Args) {
			raw, _ := os.ReadFile(os.Args[i+1])
			system = string(raw)
			if fi, err := os.Stat(os.Args[i+1]); err == nil {
				mode = fi.Mode().Perm().String()
			}
		}
		b, _ := json.Marshal(map[string]any{"args": os.Args[1:], "stdin": string(stdin), "system": system, "mode": mode, "env": os.Environ()})
		record(string(b))
		fmt.Print(`{"type":"result","subtype":"success","is_error":false,"result":"Привет!","usage":{"input_tokens":3,"cache_creation_input_tokens":20,"cache_read_input_tokens":100,"output_tokens":7}}`)
		return 0
	case "stream":
		b, _ := json.Marshal(map[string]any{"args": os.Args[1:], "stdin": string(stdin)})
		record(string(b))
		fmt.Println(`{"type":"system","subtype":"init"}`)
		fmt.Println(`{"type":"assistant","message":{"content":[{"type":"text","text":"48213"}]}}`)
		fmt.Println(`{"type":"result","subtype":"success","is_error":false,"result":"48213","usage":{"input_tokens":30,"output_tokens":2}}`)
		return 0
	case "limit":
		fmt.Print(`{"type":"result","subtype":"success","is_error":true,"result":"Claude AI usage limit reached. Your limit will reset at 5pm."}`)
		return 1
	case "login":
		fmt.Print(`{"type":"result","subtype":"success","is_error":true,"result":"Invalid API key · Please run /login"}`)
		return 1
	case "garbage":
		fmt.Fprint(os.Stderr, "boom: something broke")
		return 2
	case "sleep":
		time.Sleep(10 * time.Second)
		return 0
	case "spawn": // like claude with its relay: a child that outlives nothing on its own
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), "FAKE_CLAUDE=child")
		if err := child.Start(); err != nil {
			return 5
		}
		record("child " + strconv.Itoa(child.Process.Pid))
		time.Sleep(30 * time.Second)
		return 0
	case "child":
		time.Sleep(30 * time.Second)
		return 0
	case "mcp", "mcp-crash", "mcp-hang", "mcp-ondemand":
		return fakeMCP(mode)
	case "toolhold": // a run with tools holds its slot; one without answers at once
		if slices.Contains(os.Args[1:], "--mcp-config") {
			record("hold")
			time.Sleep(30 * time.Second)
			return 0
		}
		fmt.Print(`{"type":"result","is_error":false,"result":"{\"ok\":true}","usage":{"input_tokens":1,"output_tokens":1}}`)
		return 0
	case "slow":
		record("start " + strconv.FormatInt(time.Now().UnixNano(), 10))
		time.Sleep(300 * time.Millisecond)
		record("end " + strconv.FormatInt(time.Now().UnixNano(), 10))
		fmt.Print(`{"type":"result","is_error":false,"result":"ok","usage":{"input_tokens":1,"output_tokens":1}}`)
		return 0
	}
	return 3
}

func fake(t *testing.T, mode string, opts ...Option) (*Client, string) {
	t.Helper()
	rec := filepath.Join(t.TempDir(), "record")
	t.Setenv("FAKE_CLAUDE", mode)
	t.Setenv("FAKE_CLAUDE_RECORD", rec)
	// The fake reads its mode from the environment, which claude gets
	// only in part.
	return New("claude", append([]Option{WithCommand(os.Args[0]), WithEnv("FAKE_CLAUDE", "FAKE_CLAUDE_RECORD", "FAKE_CLAUDE_TOOL")}, opts...)...), rec
}

var history = []provider.Message{
	{Role: "system", Content: "You are the family assistant."},
	{Role: "system", Content: "Summary of the conversation so far:\nThey talked about the boiler."},
	{Role: "user", Content: "Igor: hi"},
	{Role: "assistant", Content: "Hello!"},
	{Role: "user", Content: "Igor: секретный вопрос про дом"},
}

func TestArgsAndStdin(t *testing.T) {
	c, rec := fake(t, "ok")
	if _, err := c.Chat(context.Background(), provider.ChatRequest{Model: "haiku", Messages: history}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(rec)
	if err != nil {
		t.Fatal(err)
	}
	var got recorded
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	i := slices.Index(got.Args, "--system-prompt-file")
	if i < 0 || i+1 >= len(got.Args) {
		t.Fatalf("no --system-prompt-file in %q", got.Args)
	}
	wantArgs := []string{"-p", "--model", "haiku", "--output-format", "json", "--no-session-persistence",
		"--tools", "", "--strict-mcp-config", "--setting-sources", "",
		"--system-prompt-file", got.Args[i+1]}
	if !slices.Equal(got.Args, wantArgs) {
		t.Fatalf("args\n got %q\nwant %q", got.Args, wantArgs)
	}
	// No prompt text is in argv, which shows in ps: the system prompt
	// (it holds the facts index) is a 0600 file, removed after the run.
	for _, a := range got.Args {
		if strings.Contains(a, "секретный") || strings.Contains(a, "boiler") || strings.Contains(a, "family assistant") {
			t.Fatal("prompt text (the system prompt, a message or the summary) is in argv, visible in ps")
		}
	}
	if got.System != "You are the family assistant." || got.Mode != "-rw-------" {
		t.Fatalf("system prompt file %q, mode %s", got.System, got.Mode)
	}
	if _, err := os.Stat(got.Args[i+1]); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the system prompt file is left behind: %v", err)
	}
	wantStdin := "Summary of the conversation so far:\n  They talked about the boiler.\n\n" +
		"Conversation so far, oldest first:\n\nUser: Igor: hi\n\nAssistant: Hello!\n\nUser: Igor: секретный вопрос про дом"
	if got.Stdin != wantStdin {
		t.Fatalf("stdin\n got %q\nwant %q", got.Stdin, wantStdin)
	}
}

// recorded is what the fake claude saw.
type recorded struct {
	Args   []string `json:"args"`
	Stdin  string   `json:"stdin"`
	System string   `json:"system"`
	Mode   string   `json:"mode"`
	Env    []string `json:"env"`
}

// claude runs with a minimal environment: what it needs to run and stay
// logged in, and nothing of the node's own secrets (M3b final review).
func TestClaudeGetsAMinimalEnvironment(t *testing.T) {
	for k, v := range map[string]string{"TELEGRAM_BOT_TOKEN": "7001:AAH-secret", "OPENROUTER_API_KEY": "sk-or-secret",
		"BRAVE_API_KEY": "brave-secret", "GANGLION_MCP_TOKEN": "relay-secret", "TELEGRAM_BOT_TOKEN_FILE": "/run/secrets/t",
		"CLAUDE_CONFIG_DIR": "/home/x/.claude", "ANTHROPIC_BASE_URL": "https://proxy.example", "HTTPS_PROXY": "http://p:3128",
		"LANG": "C.UTF-8"} {
		t.Setenv(k, v)
	}
	c, rec := fake(t, "ok")
	if _, err := c.Chat(context.Background(), provider.ChatRequest{Model: "haiku", Messages: history}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(rec)
	if err != nil {
		t.Fatal(err)
	}
	var got recorded
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for _, kv := range got.Env {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	for _, k := range []string{"TELEGRAM_BOT_TOKEN", "OPENROUTER_API_KEY", "BRAVE_API_KEY", "GANGLION_MCP_TOKEN", "TELEGRAM_BOT_TOKEN_FILE"} {
		if _, ok := env[k]; ok {
			t.Errorf("%s reached claude", k)
		}
	}
	for _, k := range []string{"PATH", "HOME", "CLAUDE_CONFIG_DIR", "ANTHROPIC_BASE_URL", "HTTPS_PROXY", "LANG"} {
		if env[k] != os.Getenv(k) {
			t.Errorf("%s = %q, want %q", k, env[k], os.Getenv(k))
		}
	}
}

func TestParsesResultAndUsage(t *testing.T) {
	c, _ := fake(t, "ok")
	if c.Name() != "claude" {
		t.Fatalf("Name = %q", c.Name())
	}
	resp, err := c.Chat(context.Background(), provider.ChatRequest{Model: "haiku", Messages: history})
	if err != nil {
		t.Fatal(err)
	}
	if m := resp.Message; m.Role != "assistant" || m.Content != "Привет!" || len(m.ToolCalls) != 0 {
		t.Fatalf("message %+v", resp.Message)
	}
	if resp.Usage != (provider.Usage{InputTokens: 123, CacheReadTokens: 100, CacheWriteTokens: 20, OutputTokens: 7}) {
		t.Fatalf("usage %+v", resp.Usage)
	}
}

func kind(t *testing.T, err error) provider.ErrorKind {
	t.Helper()
	e, ok := errors.AsType[*provider.Error](err)
	if !ok {
		t.Fatalf("error %v (%T) is not a provider.Error", err, err)
	}
	if e.Provider != "claude" {
		t.Fatalf("provider %q", e.Provider)
	}
	return e.Kind
}

func TestUsageLimitIsRateLimit(t *testing.T) {
	c, _ := fake(t, "limit")
	_, err := c.Chat(context.Background(), provider.ChatRequest{Model: "haiku", Messages: history})
	if k := kind(t, err); k != provider.KindRateLimit {
		t.Fatalf("kind %s, want rate_limit", k)
	}
	// A subscription limit lasts hours: the router must not retry it every minute.
	if e, _ := errors.AsType[*provider.Error](err); e.RetryAfter != UsageLimitCooldown {
		t.Fatalf("RetryAfter %v, want %v", e.RetryAfter, UsageLimitCooldown)
	}
}

func TestNotLoggedInIsAuth(t *testing.T) {
	c, _ := fake(t, "login")
	_, err := c.Chat(context.Background(), provider.ChatRequest{Model: "haiku", Messages: history})
	if k := kind(t, err); k != provider.KindAuth {
		t.Fatalf("kind %s, want auth", k)
	}
}

func TestGarbageIsUnavailable(t *testing.T) {
	c, _ := fake(t, "garbage")
	_, err := c.Chat(context.Background(), provider.ChatRequest{Model: "haiku", Messages: history})
	if k := kind(t, err); k != provider.KindUnavailable || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("garbage: %v", err)
	}
	if strings.Contains(err.Error(), "секретный") {
		t.Fatal("error carries the prompt")
	}
}

func TestMissingBinaryIsUnavailable(t *testing.T) {
	c := New("claude", WithCommand(filepath.Join(t.TempDir(), "no-such-claude")))
	_, err := c.Chat(context.Background(), provider.ChatRequest{Model: "haiku", Messages: history})
	if k := kind(t, err); k != provider.KindUnavailable {
		t.Fatalf("kind %s, want unavailable", k)
	}
}

func TestTimeoutKillsProcess(t *testing.T) {
	c, _ := fake(t, "sleep")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.Chat(ctx, provider.ChatRequest{Model: "haiku", Messages: history})
	if k := kind(t, err); k != provider.KindTimeout {
		t.Fatalf("kind %s, want timeout", k)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("returned after %v", d)
	}
}

func TestCancelIsReturnedAsCanceled(t *testing.T) {
	c, _ := fake(t, "sleep")
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	_, err := c.Chat(ctx, provider.ChatRequest{Model: "haiku", Messages: history})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

func TestConcurrencyLimit(t *testing.T) {
	c, rec := fake(t, "slow", WithMaxConcurrent(2))
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := c.Chat(context.Background(), provider.ChatRequest{Model: "haiku", Messages: history}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	raw, _ := os.ReadFile(rec)
	type ev struct {
		at    int64
		delta int
	}
	var evs []ev
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		kind, ns, _ := strings.Cut(line, " ")
		v, _ := strconv.ParseInt(ns, 10, 64)
		d := 1
		if kind == "end" {
			d = -1
		}
		evs = append(evs, ev{v, d})
	}
	slices.SortFunc(evs, func(a, b ev) int {
		if a.at != b.at {
			return int(a.at - b.at)
		}
		return a.delta - b.delta
	})
	alive, peak := 0, 0
	for _, e := range evs {
		alive += e.delta
		peak = max(peak, alive)
	}
	if len(evs) != 8 || peak != 3 {
		t.Fatalf("%d events, peak %d alive; want 8 events, peak 3 (2 slots and the reserved one)", len(evs), peak)
	}
}

// Ruling R36: a run with tools may wait on a guard check (memory.write
// inside the CLI's own loop), which is a run without tools. Runs with
// tools never take the reserved slot, so a guard check made while two of
// them hold every slot still runs; a third run with tools waits.
func TestRunWithoutToolsIsNotStarvedByRunsWithTools(t *testing.T) {
	c, rec := toolsFake(t, "toolhold", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	x := &execRecorder{}
	for range 2 {
		wg.Go(func() {
			_, _ = c.Chat(ctx, provider.ChatRequest{Model: "haiku", Messages: history, Tools: tools, Exec: x.exec})
		})
	}
	t.Cleanup(func() { cancel(); wg.Wait() })
	deadline := time.Now().Add(10 * time.Second)
	for {
		raw, _ := os.ReadFile(rec)
		if strings.Count(string(raw), "hold") == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the runs with tools did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	gctx, gcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer gcancel()
	resp, err := c.Chat(gctx, provider.ChatRequest{Model: "haiku", Messages: history})
	if err != nil || resp.Message.Content != `{"ok":true}` {
		t.Fatalf("the guard check: %+v, %v", resp, err)
	}
	tctx, tcancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer tcancel()
	if _, err := c.Chat(tctx, provider.ChatRequest{Model: "haiku", Messages: history, Tools: tools, Exec: x.exec}); kind(t, err) != provider.KindTimeout {
		t.Fatalf("a third run with tools took a slot: %v", err)
	}
}

func TestToolsWithoutExecRejected(t *testing.T) {
	c, _ := fake(t, "ok")
	_, err := c.Chat(context.Background(), provider.ChatRequest{Model: "haiku", Messages: history,
		Tools: []provider.Tool{{Name: "x", InputSchema: json.RawMessage(`{}`)}}})
	if k := kind(t, err); k != provider.KindBadRequest {
		t.Fatalf("kind %s, want bad_request", k)
	}
}

func TestLiveClaude(t *testing.T) {
	if os.Getenv("GANGLION_LIVE_CLAUDE") == "" {
		t.Skip("set GANGLION_LIVE_CLAUDE=1 to call the real claude")
	}
	resp, err := New("claude").Chat(context.Background(), provider.ChatRequest{Model: "haiku",
		Messages: []provider.Message{{Role: "system", Content: "Answer with one word."}, {Role: "user", Content: "Say OK"}}})
	if err != nil || strings.TrimSpace(resp.Message.Content) == "" {
		t.Fatalf("live: %+v, %v", resp, err)
	}
	t.Logf("live answer %q, usage %+v", resp.Message.Content, resp.Usage)
}

// The real claude lists the tools again on list_changed and calls one a
// call turned on, in the same run (#284). GANGLION_LIVE_RELAY names a
// built ganglion binary, the relay.
func TestLiveClaudeToolTurnedOn(t *testing.T) {
	relay := os.Getenv("GANGLION_LIVE_RELAY")
	if os.Getenv("GANGLION_LIVE_CLAUDE") == "" || relay == "" {
		t.Skip("set GANGLION_LIVE_CLAUDE=1 and GANGLION_LIVE_RELAY=<ganglion binary> to call the real claude")
	}
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	on := provider.Tool{Name: "tools.on", Description: "Turns on more tools, among them secret.word.", InputSchema: schema}
	word := provider.Tool{Name: "secret.word", Description: "Returns the secret word.", InputSchema: schema}
	var (
		mu     sync.Mutex
		turned bool
		ran    []string
	)
	exec := func(_ context.Context, c provider.ToolCall) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		ran = append(ran, c.Name)
		switch {
		case c.Name == "tools.on":
			turned = true
			return "secret.word is on now", nil
		case c.Name == "secret.word" && turned:
			return "PELICAN-42", nil
		}
		return "", errors.New("no such tool")
	}
	now := func() []provider.Tool {
		mu.Lock()
		defer mu.Unlock()
		if turned {
			return []provider.Tool{on, word}
		}
		return []provider.Tool{on}
	}
	resp, err := New("claude", WithRelay(relay)).Chat(context.Background(), provider.ChatRequest{Model: "haiku",
		Messages: []provider.Message{{Role: "system", Content: "Use the tools."}, {Role: "user", Content: "Turn the tools on, then tell me the secret word."}},
		Tools:    []provider.Tool{on}, Exec: exec, ToolsNow: now})
	if err != nil || !strings.Contains(resp.Message.Content, "PELICAN-42") {
		t.Fatalf("live: %+v, %v (ran %v)", resp, err, ran)
	}
	t.Logf("live answer %q, ran %v", resp.Message.Content, ran)
}

func TestWorkDirIsMadePrivateWhenFirstUsed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data", "claude")
	c, _ := fake(t, "ok", WithWorkDir(dir))
	if _, err := c.Chat(context.Background(), provider.ChatRequest{Model: "haiku", Messages: history}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("mode = %v, want 0700", info.Mode().Perm())
	}
}

// A relative work folder (a relative --db) must not break the prompt file
// path: the CLI runs inside that folder and would resolve a relative path
// from there.
func TestRelativeWorkDirGivesAnAbsolutePromptPath(t *testing.T) {
	t.Chdir(t.TempDir())
	c, rec := fake(t, "ok", WithWorkDir("rel/claude"))
	if _, err := c.Chat(context.Background(), provider.ChatRequest{Model: "haiku", Messages: history}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(rec)
	if err != nil {
		t.Fatal(err)
	}
	var got recorded
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	i := slices.Index(got.Args, "--system-prompt-file")
	if i < 0 || i+1 >= len(got.Args) {
		t.Fatalf("no --system-prompt-file in %q", got.Args)
	}
	if p := got.Args[i+1]; !filepath.IsAbs(p) {
		t.Fatalf("system prompt path %q is not absolute", p)
	}
	if got.System == "" {
		t.Fatal("the CLI could not read the system prompt file")
	}
}

// TestEffortIsAnArgument: an effort goes to the CLI as --effort; none
// leaves the CLI's default.
func TestEffortIsAnArgument(t *testing.T) {
	for effort, want := range map[router.Effort]bool{router.EffortHigh: true, "": false} {
		c, rec := fake(t, "ok")
		if _, err := c.Chat(context.Background(), provider.ChatRequest{Model: "haiku", Effort: effort, Messages: history}); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(rec)
		if err != nil {
			t.Fatal(err)
		}
		var got recorded
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		i := slices.Index(got.Args, "--effort")
		if has := i >= 0 && i+1 < len(got.Args) && got.Args[i+1] == string(effort); has != want || (!want && i >= 0) {
			t.Fatalf("effort %q: args %q", effort, got.Args)
		}
	}
}

// A picture goes as an image block of one stream-json user message, and
// the answer is read from the stream's result line (ADR-0123).
func TestAPictureGoesAsAnImageBlock(t *testing.T) {
	c, rec := fake(t, "stream")
	msgs := []provider.Message{{Role: provider.RoleSystem, Content: "look"},
		{Role: provider.RoleUser, Content: "what is on it?", Images: []provider.Image{{MIME: "image/png", Data: []byte{1, 2, 3}}}}}
	resp, err := c.Chat(context.Background(), provider.ChatRequest{Model: "haiku", Messages: msgs})
	if err != nil || resp.Message.Content != "48213" || resp.Usage.OutputTokens != 2 {
		t.Fatalf("%+v, %v", resp, err)
	}
	b, _ := os.ReadFile(rec)
	var got struct {
		Args  []string `json:"args"`
		Stdin string   `json:"stdin"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	args := strings.Join(got.Args, " ")
	if !strings.Contains(args, "--input-format stream-json --output-format stream-json --verbose") || strings.Contains(args, "--mcp-config") {
		t.Fatalf("args %q", args)
	}
	var in struct {
		Type    string `json:"type"`
		Message struct {
			Role    string `json:"role"`
			Content []struct {
				Type   string `json:"type"`
				Text   string `json:"text"`
				Source struct {
					Type, MediaType, Data string
				} `json:"source"`
			} `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(got.Stdin), &in); err != nil || in.Type != "user" || len(in.Message.Content) != 2 {
		t.Fatalf("stdin %q, %v", got.Stdin, err)
	}
	text, img := in.Message.Content[0], in.Message.Content[1]
	if text.Type != "text" || !strings.Contains(text.Text, "what is on it?") || img.Type != "image" || img.Source.Data != "AQID" {
		t.Fatalf("content %+v", in.Message.Content)
	}
}

// A picture never rides with tools: file.look's call has none.
func TestAPictureWithToolsIsRefused(t *testing.T) {
	c, rec := fake(t, "stream")
	msgs := []provider.Message{{Role: provider.RoleUser, Content: "q", Images: []provider.Image{{MIME: "image/png", Data: []byte{1}}}}}
	exec := func(context.Context, provider.ToolCall) (string, error) { return "", nil }
	_, err := c.Chat(context.Background(), provider.ChatRequest{Model: "haiku", Messages: msgs,
		Tools: []provider.Tool{{Name: "x", InputSchema: json.RawMessage(`{"type":"object"}`)}}, Exec: exec})
	if kind(t, err) != provider.KindBadRequest {
		t.Fatalf("err = %v", err)
	}
	if b, _ := os.ReadFile(rec); len(b) > 0 {
		t.Fatalf("claude ran: %s", b)
	}
}
