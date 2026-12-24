package runner

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/igorrius/qjs"

	"github.com/igorrius/ganglion/pdk"
)

const (
	// jsMain is the name a JavaScript module's source is evaluated under; it
	// is what a stack trace shows.
	jsMain = "main.js"
	// jsStack is the QuickJS stack of an instance: about 120 nested calls. The
	// engine is built with a WebAssembly stack of 64 KiB, and QuickJS must stop
	// before it: an endless recursion is then a RangeError the module can
	// read, not a broken instance.
	jsStack = 40 << 10
	// jsHostFunc is the global the prelude takes the host bridge from, and
	// deletes.
	jsHostFunc = "__ganglion_host"
)

// jsPrelude builds the module's `ganglion` object over the host bridge and
// evaluates to the function that runs one call.
//
//go:embed prelude.js
var jsPrelude string

// jsLoad hands the module's exports to the function the prelude made.
const jsLoad = `import * as main from "` + jsMain + `"; globalThis.__ganglion_main = main;`

// thrownError is an exception from the module's top-level code, in its words.
type thrownError string

func (e thrownError) Error() string { return string(e) }

// jsEngine runs a JavaScript module in QuickJS (R-RUN-21, ADR-0130). A call
// gets a fresh instance: the WebAssembly memory of the engine, with the
// manifest's limits, no files, no network and no process.
type jsEngine struct {
	m      *Module
	source string
}

// newJSEngine checks that source parses, without running it. The first one in
// the process compiles QuickJS, about half a second, so that no call's time
// limit pays for it.
func newJSEngine(ctx context.Context, m *Module, source []byte) (*jsEngine, error) {
	if bytes.IndexByte(source, 0) >= 0 {
		return nil, fmt.Errorf("runner: compile %s: the source holds a NUL byte", m.manifest.Name)
	}
	e := &jsEngine{m: m, source: string(source)}
	err := e.instance(ctx, func(c *qjs.Context) error {
		_, err := c.Compile(jsMain, qjs.Code(e.source), qjs.TypeModule())
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("runner: compile %s: %w", m.manifest.Name, err)
	}
	return e, nil
}

// CheckJS checks that source is one JavaScript module that parses, without
// running it. The error is the parser's, with the place in main.js.
func CheckJS(ctx context.Context, name string, source []byte) error {
	ctx, cancel := context.WithTimeout(ctx, DefaultTimeout)
	defer cancel()
	m := &Module{manifest: Manifest{Name: name, Limits: Limits{Memory: DefaultMemory, Timeout: DefaultTimeout}}}
	_, err := newJSEngine(ctx, m, source)
	return err
}

// close implements engine: every instance is gone with its call.
func (e *jsEngine) close(context.Context) error { return nil }

// run implements engine.
func (e *jsEngine) run(ctx context.Context, input []byte) ([]byte, callResult, error) {
	var out string
	err := e.instance(ctx, func(c *qjs.Context) error {
		var err error
		out, err = e.call(ctx, c, string(input))
		return err
	})
	var thrown thrownError
	switch {
	case ctx.Err() == nil && err == nil:
		return []byte(out), resultOK, nil
	case ctx.Err() == nil && errors.As(err, &thrown) && !strings.HasPrefix(string(thrown), "InternalError"):
		// The module threw before its handle ran: a failure of its own.
		raw, err := marshal(pdk.Output{Kind: pdk.KindException, Error: string(thrown)})
		return raw, resultOK, err
	}
	if err != nil {
		err = firstLine(err.Error())
	}
	result, err := e.m.callError(ctx, "handle", err, "")
	return nil, result, err
}

// call loads the module into c and runs its handle on input.
func (e *jsEngine) call(ctx context.Context, c *qjs.Context, input string) (string, error) {
	c.SetFunc(jsHostFunc, func(this *qjs.This) (*qjs.Value, error) {
		return e.host(ctx, this)
	})
	handle, err := c.Eval("ganglion.js", qjs.Code(jsPrelude))
	if err != nil {
		return "", fmt.Errorf("prelude: %w", err)
	}
	for _, s := range []struct{ name, code string }{{jsMain, e.source}, {"load.js", jsLoad}} {
		if _, err := c.Eval(s.name, qjs.Code(s.code), qjs.TypeModule()); err != nil {
			return "", thrownError(err.Error())
		}
	}
	answer, err := c.Invoke(handle, c.NewUndefined(), c.NewString(input))
	if err != nil {
		return "", firstLine(err.Error())
	}
	if answer, err = answer.Await(); err != nil {
		return "", firstLine(err.Error()) // an InternalError: the prelude catches the rest
	}
	return answer.String(), nil
}

// instance makes a QuickJS instance, hands it to use and drops it. The
// library panics where a WebAssembly call fails (the context ended, the
// module broke the engine), so a panic is an error here.
func (e *jsEngine) instance(ctx context.Context, use func(*qjs.Context) error) (err error) {
	run, cancel := context.WithCancel(ctx)
	var rt *qjs.Runtime
	defer func() {
		if p := recover(); p != nil {
			err = firstLine(fmt.Sprint(p))
		}
		// With its context ended the runtime is not asked to free its heap
		// first, which an instance the module broke cannot do: it all goes
		// with the WebAssembly memory.
		cancel()
		rt.Close()
	}()
	rt, err = qjs.New(qjs.Option{
		CWD:                noFiles(),
		Context:            run,
		CloseOnContextDone: true,
		MemoryLimit:        int(e.m.manifest.Limits.Memory),
		MaxStackSize:       jsStack,
		Stdout:             io.Discard,
		Stderr:             io.Discard,
	})
	if err != nil {
		return err
	}
	return use(rt.Context())
}

// noFiles is the folder an instance mounts, and it does not exist: its name
// is random for the process, so nobody can put it there. The library mounts
// the process's own folder when it is given none.
var noFiles = sync.OnceValue(func() string {
	return filepath.Join(os.TempDir(), "ganglion-none-"+rand.Text())
})

// firstLine is the error that s begins with, without the stack after it.
func firstLine(s string) error {
	line, _, _ := strings.Cut(s, "\n")
	return errors.New(line)
}

// jsHostCall is a host function as the bridge calls it: up to two arguments,
// already strings, and the code a WebAssembly module would get. An answer is
// left in m.pending.
type jsHostCall func(ctx context.Context, m *Module, a, b string) int32

// jsHostCalls are the host functions of a JavaScript module: the same methods
// a WebAssembly module's imports call, so the same checks.
var jsHostCalls = map[string]jsHostCall{
	"log": func(_ context.Context, m *Module, text, _ string) int32 {
		m.deps.Logger.Info(text, "module", m.manifest.Name)
		return 0
	},
	"now": func(_ context.Context, m *Module, _, _ string) int32 {
		return m.offer(strconv.FormatInt(m.deps.Clock().UnixMilli(), 10), true)
	},
	"config_get": func(ctx context.Context, m *Module, key, _ string) int32 { return m.configGet(ctx, key) },
	"secret_get": func(ctx context.Context, m *Module, name, _ string) int32 { return m.secretGet(ctx, name) },
	"state_get":  func(ctx context.Context, m *Module, key, _ string) int32 { return m.stateGet(ctx, key) },
	"state_put": func(ctx context.Context, m *Module, key, value string) int32 {
		m.statePut(ctx, key, value)
		return 0
	},
	"http_fetch": func(ctx context.Context, m *Module, request, _ string) int32 { return m.jsFetch(ctx, request) },
	"cell_get":   func(ctx context.Context, m *Module, id, _ string) int32 { return m.cellGet(ctx, id) },
	"cell_report": func(ctx context.Context, m *Module, name, value string) int32 {
		return m.cellReport(ctx, name, []byte(value))
	},
	"notify": func(ctx context.Context, m *Module, text, _ string) int32 { return m.notify(ctx, text) },
	"emit": func(ctx context.Context, m *Module, port, payload string) int32 {
		return m.emit(ctx, port, []byte(payload))
	},
	"call": func(ctx context.Context, m *Module, port, request string) int32 {
		return m.call(ctx, port, []byte(request))
	},
}

// jsAnswer is what the bridge returns to the prelude.
type jsAnswer struct {
	Code  int32  `json:"code"`
	Value string `json:"value"`
}

// host is the bridge: one JSON array of strings in (the function's name and
// its arguments), a jsAnswer out. JSON carries every string whole, where the
// library cuts one at a NUL.
func (e *jsEngine) host(ctx context.Context, this *qjs.This) (*qjs.Value, error) {
	var args [3]string
	if len(this.Args()) != 1 {
		return nil, errors.New("host: one argument")
	}
	in := this.Args()[0]
	defer in.Free()
	if err := json.Unmarshal([]byte(in.String()), &args); err != nil {
		return nil, errors.New("host: a JSON array of strings")
	}
	call, ok := jsHostCalls[args[0]]
	if !ok {
		return nil, errors.New("host: no such function")
	}
	e.m.pending = nil
	a := jsAnswer{Code: call(ctx, e.m, args[1], args[2])}
	a.Value, e.m.pending = string(e.m.pending), nil
	raw, err := marshal(a)
	if err != nil {
		return nil, err
	}
	return this.Context().NewString(string(raw)), nil
}

// jsRequest and jsResponse are a fetch as JavaScript has it: bodies are text.
type jsRequest struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
}

type jsResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
	Error   string            `json:"error"`
}

// jsFetch is fetch for the bridge; bytes of the answer that are not UTF-8 are
// replaced.
func (m *Module) jsFetch(ctx context.Context, request string) int32 {
	var req jsRequest
	if err := json.Unmarshal([]byte(request), &req); err != nil {
		return -1
	}
	resp := m.fetch(ctx, pdk.Request{Method: req.Method, URL: req.URL, Headers: req.Headers, Body: []byte(req.Body)})
	raw, err := marshal(jsResponse{Status: resp.Status, Headers: resp.Headers, Error: resp.Error,
		Body: strings.ToValidUTF8(string(resp.Body), "\uFFFD")})
	return m.offer(string(raw), err == nil)
}
