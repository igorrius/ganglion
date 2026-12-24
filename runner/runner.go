// Package runner runs modules (reflexes) with only the host functions their
// manifest grants (docs/spec.md, section 7.5): WebAssembly on wazero, and
// JavaScript in QuickJS, which is itself WebAssembly on wazero (ADR-0130).
//
// The ABI of a WebAssembly module (ADR-0011): the
// module exports handle(inLen u32) u64 and imports host functions from the
// "ganglion" module; data crosses the boundary as JSON (see package pdk).
// Each call gets a fresh module instance, so a trap or timeout never leaves
// a broken instance behind (R-RUN-2); persistent data lives in State.
package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/igorrius/ganglion/pdk"
)

const (
	maxHTTPResponse  = 1 << 20 // bytes a module may receive per fetch
	stderrCaptureCap = 4 << 10
)

// ErrTimeout is a call stopped at the manifest's time limit; a host that
// words the failure for a model or the owner tells it from a trap by it.
var ErrTimeout = errors.New("timed out")

// Deps are the runner's side of the host functions.
type Deps struct {
	// Secrets looks up a secret by name. Only names the manifest grants are
	// ever asked for.
	Secrets func(name string) (string, bool)
	State   State
	// Cells is the port for cell_report and cell_get; a module with no cells
	// needs none.
	Cells CellPort
	// Notify is the port for notify; nil means every call is denied.
	Notify NotifyPort
	// Emit is the port for emit; nil means no run sends.
	Emit EmitPort
	// Call is the port for call; nil means no run calls.
	Call CallPort
	// Prefix is the module's short name, the owner part of its cell ids
	// ("demo-reader" for demo-reader.soc). It defaults to the manifest's name.
	Prefix string
	HTTP   *http.Client
	Logger *slog.Logger
	// Clock is the time the module sees, through now_ms and through the
	// WASI clocks. It is for a trial run under a virtual clock; nil means
	// the real clock (time.Now).
	Clock func() time.Time
	// Quiet turns off the runner's metrics: Handle records nothing. It is
	// for a trial run, which must not touch the node's dashboard.
	Quiet bool
	// OnCall, when set, is told the kind of every host call a module
	// makes (the Call constants), before the call's own checks, so a denied
	// call counts too. ctx is the call's: it carries what the caller put in
	// Handle's context. nil reports nothing (a trial run). It is told no
	// argument and no value (R-RUN-20).
	OnCall func(ctx context.Context, kind string)
}

// Host call kinds reported to Deps.OnCall: a closed set. log, now_ms and
// take are not reported: they carry no effect the journal shows.
const (
	CallHTTPFetch  = "http.fetch"
	CallCellGet    = "cell.get"
	CallCellReport = "cell.report"
	CallNotify     = "notify"
	CallEmit       = "emit"
	CallCall       = "call"
	CallStateGet   = "state.get"
	CallStatePut   = "state.put"
	CallSecretGet  = "secret.get"
	CallConfigGet  = "config.get"
)

// CallKinds are the host call kinds in the order a run's calls are listed.
func CallKinds() []string {
	return []string{CallHTTPFetch, CallCellGet, CallCellReport, CallNotify, CallEmit, CallCall, CallStateGet, CallStatePut, CallSecretGet, CallConfigGet}
}

// called tells deps.OnCall that the module made a host call of kind.
func (m *Module) called(ctx context.Context, kind string) {
	if m.deps.OnCall != nil {
		m.deps.OnCall(ctx, kind)
	}
}

// engine runs a module's code, one fresh instance for each call: wazero for
// WebAssembly (wasm.go), QuickJS for JavaScript (js.go). It reaches the node
// only through the Module's host functions.
type engine interface {
	// run hands input, a pdk.Input, to a fresh instance and returns the
	// pdk.Output it answered, as JSON. An error is a call that did not
	// finish, with how it ended.
	run(ctx context.Context, input []byte) ([]byte, callResult, error)
	close(ctx context.Context) error
}

// Module is a compiled module ready to handle calls. Calls are serialized.
type Module struct {
	manifest Manifest
	tool     bool // a tool module (LoadTool): no log host function
	clockSet bool // deps.Clock was injected, so the WASI clocks follow it
	deps     Deps
	eng      engine
	in       instruments
	closed   sync.Once // a second Close must not release the shared code again

	mu      sync.Mutex
	pending []byte // host → module buffer, copied out by take
	// formatErr is the node's description of a cell value that did not fit
	// its type during this call; the call then ends as KindFormat.
	formatErr string
	emitted   int // events emit let through during this call, at most MaxEmitsPerRun
	calls     int // calls the module made during this call, at most MaxCallsPerRun
}

// Load compiles a module and prepares its host functions. code is a
// WebAssembly binary, or the JavaScript source when the manifest's language
// says so.
func Load(ctx context.Context, code []byte, m Manifest, deps Deps) (*Module, error) {
	return load(ctx, code, m, deps, false)
}

func load(ctx context.Context, code []byte, m Manifest, deps Deps, tool bool) (*Module, error) {
	clockSet := deps.Clock != nil
	if deps.Clock == nil {
		deps.Clock = time.Now
	}
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.DiscardHandler)
	}
	if deps.Cells == nil {
		deps.Cells = noCells{}
	}
	if deps.Emit == nil {
		deps.Emit = noEmit{}
	}
	if deps.Call == nil {
		deps.Call = noCall{}
	}
	if deps.Prefix == "" {
		deps.Prefix = m.Name
	}
	if deps.HTTP == nil {
		deps.HTTP = &http.Client{Timeout: m.Limits.Timeout}
	}
	mod := &Module{manifest: m, tool: tool, clockSet: clockSet, deps: deps, in: newInstruments()}
	var err error
	if m.Language == LanguageJS {
		mod.eng, err = newJSEngine(ctx, mod, code)
	} else {
		mod.eng, err = newWasmEngine(ctx, mod, code)
	}
	if err != nil {
		return nil, err
	}
	return mod, nil
}

// Close frees the module, its runtime and its reference to the compiled
// code: the shared cache drops the code when no load of it is open and the
// build is not one the runner keeps. A second Close does nothing.
func (m *Module) Close(ctx context.Context) error {
	var err error
	m.closed.Do(func() {
		err = m.eng.close(ctx)
	})
	return err
}

// Handle runs one call of the module within its time and memory limits.
// An error means the call itself failed (trap, timeout, out of memory); a
// module that ran and reported a failure returns an Output with OK false.
func (m *Module) Handle(ctx context.Context, in pdk.Input) (pdk.Output, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	started := time.Now()
	out, result, err := m.handle(ctx, in)
	if !m.deps.Quiet {
		m.observe(ctx, result, time.Since(started))
	}
	return out, err
}

// handle is one call of Handle; result says how it ended, for the
// metrics.
func (m *Module) handle(ctx context.Context, in pdk.Input) (pdk.Output, callResult, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, m.manifest.Limits.Timeout, errOwnLimit)
	defer cancel()

	input, err := marshal(in)
	if err != nil {
		return pdk.Output{}, resultError, err
	}
	m.formatErr = ""
	m.emitted = 0
	m.calls = 0
	raw, result, err := m.eng.run(ctx, input)
	if err != nil {
		return pdk.Output{}, result, err
	}
	var out pdk.Output
	if err := json.Unmarshal(raw, &out); err != nil {
		return pdk.Output{}, resultBadOutput, fmt.Errorf("runner: %s returned bad output: %w", m.manifest.Name, err)
	}
	if !out.OK && out.Kind == pdk.KindFormat {
		// KindFormat is the node's verdict on an answer, never a module's
		// claim: a module that sends it is an ordinary failure, so nobody
		// downstream takes its text for the node's.
		out.Kind = pdk.KindException
	}
	if m.formatErr != "" {
		out = pdk.Output{Kind: pdk.KindFormat, Error: m.formatErr, ModuleError: out.Error}
	} else {
		out = m.checkAnswer(in.Trigger, out)
	}
	if !out.OK {
		return out, resultFailed, nil
	}
	return out, resultOK, nil
}

// errOwnLimit is the cause of a call's context ending at the manifest's
// timeout, told apart from the caller's context ending first.
var errOwnLimit = errors.New("runner: the module's time limit")

// callError is a call that did not finish: a timeout, the caller's context
// ending, or a trap (out of memory among them: the module cannot grow and
// aborts). stderr is what the module wrote there.
func (m *Module) callError(ctx context.Context, stage string, err error, stderr string) (callResult, error) {
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errOwnLimit):
		return resultTimeout, fmt.Errorf("runner: %s: %w after %v", m.manifest.Name, ErrTimeout, m.manifest.Limits.Timeout)
	case cause != nil: // the caller's deadline or cancel, not the module's limit
		return resultCanceled, fmt.Errorf("runner: %s: stopped by its caller: %w", m.manifest.Name, cause)
	}
	if stderr != "" {
		return resultTrap, fmt.Errorf("runner: %s %s: %w\n%s", m.manifest.Name, stage, err, stderr)
	}
	return resultTrap, fmt.Errorf("runner: %s %s: %w", m.manifest.Name, stage, err)
}

// offer leaves a value for take and returns its length, or -1 if absent.
func (m *Module) offer(v string, ok bool) int32 {
	if !ok {
		return -1
	}
	m.pending = []byte(v)
	return int32(len(m.pending))
}

// stateGet is the state_get host function: a value of the module's state,
// left for take, or -1.
func (m *Module) stateGet(ctx context.Context, key string) int32 {
	m.called(ctx, CallStateGet)
	if !m.manifest.Capabilities.State {
		return -1
	}
	return m.offer(m.deps.State.Get(m.manifest.Name, key))
}

// statePut is the state_put host function.
func (m *Module) statePut(ctx context.Context, key, value string) {
	m.called(ctx, CallStatePut)
	if !m.manifest.Capabilities.State {
		m.deps.Logger.Warn("state write denied: no state capability", "module", m.manifest.Name)
		return
	}
	m.deps.State.Put(m.manifest.Name, key, value)
}

// secretGet is the secret_get host function: a granted secret, left for
// take, or -1.
func (m *Module) secretGet(ctx context.Context, name string) int32 {
	m.called(ctx, CallSecretGet)
	if !slices.Contains(m.manifest.Capabilities.SecretGet, name) || m.deps.Secrets == nil {
		return -1
	}
	return m.offer(m.deps.Secrets(name))
}

// configGet is the config_get host function: a value of the manifest's
// config block, left for take, or -1 when it has none.
func (m *Module) configGet(ctx context.Context, key string) int32 {
	m.called(ctx, CallConfigGet)
	v, ok := m.manifest.ConfigValues[key]
	return m.offer(v, ok)
}

// fetch is the http_fetch host function: the request goes out only to a host
// the manifest lists.
func (m *Module) fetch(ctx context.Context, req pdk.Request) pdk.Response {
	m.called(ctx, CallHTTPFetch)
	u, err := url.Parse(req.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return pdk.Response{Error: "bad URL " + req.URL}
	}
	if !slices.Contains(m.manifest.Capabilities.HTTPFetch, u.Hostname()) {
		m.deps.Logger.Warn("http.fetch denied", "module", m.manifest.Name, "host", u.Hostname())
		return pdk.Response{Error: "host " + u.Hostname() + " is not allowed by the manifest"}
	}
	method := req.Method
	if method == "" {
		method = http.MethodGet
	}
	hr, err := http.NewRequestWithContext(ctx, method, req.URL, bytes.NewReader(req.Body))
	if err != nil {
		return pdk.Response{Error: err.Error()}
	}
	for k, v := range req.Headers {
		hr.Header.Set(k, v)
	}
	resp, err := m.deps.HTTP.Do(hr)
	if err != nil {
		return pdk.Response{Error: err.Error()}
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPResponse+1))
	if err != nil {
		return pdk.Response{Error: err.Error()}
	}
	if len(body) > maxHTTPResponse {
		return pdk.Response{Error: "response body exceeds 1 MiB"}
	}
	return pdk.Response{Status: resp.StatusCode, Headers: firstValues(resp.Header), Body: body}
}

// firstValues keeps the first value of each response header under its
// lower-case name.
func firstValues(h http.Header) map[string]string {
	if len(h) == 0 {
		return nil
	}
	out := make(map[string]string, len(h))
	for k, v := range h {
		if len(v) > 0 {
			out[strings.ToLower(k)] = v[0]
		}
	}
	return out
}

// marshal encodes v without escaping '<', '>' and '&': a module that
// reads HTML gets it at its size, not six bytes per angle bracket.
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// limitedBuffer keeps the first few KiB a module writes to stderr (a Go
// panic message, for example).
type limitedBuffer struct{ bytes.Buffer }

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := stderrCaptureCap - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}
