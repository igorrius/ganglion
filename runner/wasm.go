package runner

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"

	"github.com/igorrius/ganglion/pdk"
)

const wasmPage = 64 << 10

// compilationCache is shared by every module in the process, so loading the
// same module again (a new version rollout, a restart of a role) skips the
// expensive compilation step. The cache holds a compiled module while a
// load of it is open (Module.Close) or while it is one of the recently
// loaded builds the runner keeps (kept.go); a build compiled for a trial or
// a check and never installed is freed after that.
var compilationCache = wazero.NewCompilationCache()

// wasmEngine runs a WebAssembly module on wazero.
type wasmEngine struct {
	m        *Module
	rt       wazero.Runtime
	compiled wazero.CompiledModule
}

// newWasmEngine compiles wasm for m and prepares its host functions.
func newWasmEngine(ctx context.Context, m *Module, wasm []byte) (*wasmEngine, error) {
	pages := uint32((m.manifest.Limits.Memory + wasmPage - 1) / wasmPage)
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().
		WithMemoryLimitPages(pages).
		WithCloseOnContextDone(true).
		WithCompilationCache(compilationCache))
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("runner: wasi: %w", err)
	}
	if err := m.instantiateHost(ctx, rt); err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("runner: host module: %w", err)
	}
	compiled, err := rt.CompileModule(ctx, wasm)
	if err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("runner: compile %s: %w", m.manifest.Name, err)
	}
	if compiled.ExportedFunctions()["handle"] == nil {
		_ = compiled.Close(ctx)
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("runner: module %s does not export handle", m.manifest.Name)
	}
	kept.keep(ctx, wasm)
	return &wasmEngine{m: m, rt: rt, compiled: compiled}, nil
}

// close implements engine.
func (e *wasmEngine) close(ctx context.Context) error {
	err := e.rt.Close(ctx)
	_ = e.compiled.Close(ctx) // never fails
	return err
}

// run implements engine.
func (e *wasmEngine) run(ctx context.Context, input []byte) ([]byte, callResult, error) {
	var stderr limitedBuffer
	inst, err := e.rt.InstantiateModule(experimental.WithMemoryAllocator(ctx, allocator), e.compiled, e.m.clocks(wazero.NewModuleConfig()).
		WithName("").
		WithStartFunctions("_initialize").
		WithRandSource(rand.Reader).
		WithStderr(&stderr))
	if err != nil {
		result, err := e.m.callError(ctx, "instantiate", err, stderr.String())
		return nil, result, err
	}
	defer func() { _ = inst.Close(context.Background()) }()

	e.m.pending = input
	res, err := inst.ExportedFunction("handle").Call(ctx, uint64(len(input)))
	if err != nil {
		result, err := e.m.callError(ctx, "handle", err, stderr.String())
		return nil, result, err
	}
	ptr, size := uint32(res[0]>>32), uint32(res[0])
	raw, ok := inst.Memory().Read(ptr, size)
	if !ok {
		return nil, resultBadOutput, fmt.Errorf("runner: %s returned an out-of-range result", e.m.manifest.Name)
	}
	return bytes.Clone(raw), resultOK, nil // the memory goes with the instance
}

// clocks gives the instance the real clocks, or the injected one when a
// trial run set it.
func (m *Module) clocks(cfg wazero.ModuleConfig) wazero.ModuleConfig {
	if !m.clockSet {
		return cfg.WithSysWalltime().WithSysNanotime()
	}
	return cfg.
		WithWalltime(func() (int64, int32) {
			t := m.deps.Clock()
			return t.Unix(), int32(t.Nanosecond())
		}, sys.ClockResolution(1)).
		WithNanotime(func() int64 { return m.deps.Clock().UnixNano() }, sys.ClockResolution(1))
}

// instantiateHost registers the "ganglion" host functions. Each checks the
// manifest before doing anything (R-RUN-1).
func (m *Module) instantiateHost(ctx context.Context, rt wazero.Runtime) error {
	name := m.manifest.Name
	b := rt.NewHostModuleBuilder("ganglion")
	if !m.tool {
		// A tool module reads remote text: it gets no log, so what it reads
		// never reaches the node's log (ADR-0035).
		b = b.NewFunctionBuilder().WithFunc(func(_ context.Context, mod api.Module, p, n uint32) {
			if msg, ok := mod.Memory().Read(p, n); ok {
				m.deps.Logger.Info(string(msg), "module", name)
			}
		}).Export("log")
	}
	_, err := b.
		NewFunctionBuilder().WithFunc(func() int64 {
		return m.deps.Clock().UnixMilli()
	}).Export("now_ms").
		NewFunctionBuilder().WithFunc(func(_ context.Context, mod api.Module, p uint32) {
		mod.Memory().Write(p, m.pending)
		m.pending = nil
	}).Export("take").
		NewFunctionBuilder().WithFunc(m.httpFetch).Export("http_fetch").
		NewFunctionBuilder().WithFunc(func(ctx context.Context, mod api.Module, p, n uint32) int32 {
		return m.stateGet(ctx, readString(mod, p, n))
	}).Export("state_get").
		NewFunctionBuilder().WithFunc(func(ctx context.Context, mod api.Module, kp, kn, vp, vn uint32) {
		m.statePut(ctx, readString(mod, kp, kn), readString(mod, vp, vn))
	}).Export("state_put").
		NewFunctionBuilder().WithFunc(func(ctx context.Context, mod api.Module, p, n uint32) int32 {
		return m.secretGet(ctx, readString(mod, p, n))
	}).Export("secret_get").
		NewFunctionBuilder().WithFunc(func(ctx context.Context, mod api.Module, np, nn, vp, vn uint32) int32 {
		v, _ := mod.Memory().Read(vp, vn)
		return m.cellReport(ctx, readString(mod, np, nn), bytes.Clone(v))
	}).Export("cell_report").
		NewFunctionBuilder().WithFunc(func(ctx context.Context, mod api.Module, p, n uint32) int32 {
		return m.cellGet(ctx, readString(mod, p, n))
	}).Export("cell_get").
		NewFunctionBuilder().WithFunc(func(ctx context.Context, mod api.Module, p, n uint32) int32 {
		return m.notify(ctx, readString(mod, p, n))
	}).Export("notify").
		NewFunctionBuilder().WithFunc(m.emitCall).Export("emit").
		NewFunctionBuilder().WithFunc(m.callCall).Export("call").
		NewFunctionBuilder().WithFunc(func(ctx context.Context, mod api.Module, p, n uint32) int32 {
		return m.configGet(ctx, readString(mod, p, n))
	}).Export("config_get").
		Instantiate(ctx)
	return err
}

// httpFetch is the http_fetch host function as the module's memory sees it:
// it leaves the response for take and returns its length.
func (m *Module) httpFetch(ctx context.Context, mod api.Module, p, n uint32) uint32 {
	b, _ := mod.Memory().Read(p, n)
	var req pdk.Request
	var resp pdk.Response
	if err := json.Unmarshal(b, &req); err != nil {
		m.called(ctx, CallHTTPFetch)
		resp.Error = "bad request: " + err.Error()
	} else {
		resp = m.fetch(ctx, req)
	}
	m.pending, _ = json.Marshal(resp)
	return uint32(len(m.pending))
}

func readString(mod api.Module, p, n uint32) string {
	b, _ := mod.Memory().Read(p, n)
	return string(b)
}
