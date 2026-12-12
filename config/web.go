package config

import (
	"errors"
	"log/slog"
	"time"

	"github.com/igorrius/ganglion/agent"
	"github.com/igorrius/ganglion/files"
	"github.com/igorrius/ganglion/links"
	"github.com/igorrius/ganglion/modstore"
	"github.com/igorrius/ganglion/modstore/release"
	"github.com/igorrius/ganglion/modules/html2md"
	"github.com/igorrius/ganglion/pdf"
	"github.com/igorrius/ganglion/provider"
	"github.com/igorrius/ganglion/router"
	"github.com/igorrius/ganglion/runner"
	"github.com/igorrius/ganglion/sandbox"
	"github.com/igorrius/ganglion/secrets"
	"github.com/igorrius/ganglion/secrets/vault"
	"github.com/igorrius/ganglion/settings"
	"github.com/igorrius/ganglion/tool"
	"github.com/igorrius/ganglion/tool/builtin"
	"github.com/igorrius/ganglion/vision"
	"github.com/igorrius/ganglion/web"
	"github.com/samber/do/v2"
)

// Modules provides the module store with html2md, the built-in module
// whose updates come from the project's releases (R-RUN-8, ADR-0041).
func Modules() do.Provider[*modstore.Store] {
	return func(i do.Injector) (*modstore.Store, error) {
		s, err := modstore.Open(do.MustInvoke[Startup](i), do.MustInvoke[Database](i).DB, do.MustInvoke[Bootstrap](i).ModulesDir,
			time.Now, runner.Deps{Logger: do.MustInvoke[*slog.Logger](i)},
			modstore.Builtin{Name: html2mdName, Wasm: html2md.Wasm, Manifest: html2md.Manifest, SelfTest: html2md.SelfTest,
				Ceiling: modstore.Ceiling{ABI: html2md.ABI, MaxMemory: html2md.MaxMemory, MaxTimeout: html2md.MaxTimeout}})
		if err != nil {
			return nil, err
		}
		// A build is checked against the links the node's file holds now.
		file := settings.LinksFile{Path: settingsFile(do.MustInvoke[Bootstrap](i))}
		s.UseLinks(func() ([]links.Link, error) {
			ls, err := file.Links()
			out := make([]links.Link, len(ls))
			for i, l := range ls {
				out[i] = links.Link(l)
			}
			return out, err
		})
		return s, nil
	}
}

// html2mdName is the built-in module's name, in the store and its manifest.
const html2mdName = "html2md"

// ModuleAdmin provides what /modules drives: the store and the project's
// release channel.
func ModuleAdmin() do.Provider[agent.Modules] {
	return func(i do.Injector) (agent.Modules, error) {
		return modstore.Admin{Store: do.MustInvoke[*modstore.Store](i), Source: release.NewGitHub(release.ProjectRepo)}, nil
	}
}

// HTML2MD provides html2md as the store switches it, compiled on the
// first HTML page (ADR-0035).
func HTML2MD() do.Provider[*runner.SwapTool] {
	return func(i do.Injector) (*runner.SwapTool, error) {
		t, ok := do.MustInvoke[*modstore.Store](i).Tool(html2mdName)
		if !ok {
			return nil, errors.New("config: no html2md in the module store")
		}
		return t, nil
	}
}

// Fetcher provides web.fetch's reader with the default limits, HTML
// converted by html2md.
func Fetcher() do.Provider[*web.Fetcher] {
	return func(i do.Injector) (*web.Fetcher, error) {
		return web.NewFetcher(web.DefaultFetchConfig(), web.NewModuleConverter(do.MustInvoke[*runner.SwapTool](i))), nil
	}
}

// BraveSearch provides the Brave backend with the key from the settings.
func BraveSearch() do.Provider[web.Searcher] {
	return func(i do.Injector) (web.Searcher, error) {
		return web.NewBrave(do.MustInvoke[Bootstrap](i).Agent.BraveKey), nil
	}
}

// StoredKeySearch provides the search of a node started without a key:
// Brave while the node's store holds the secret agent.search.brave_key
// names, read at each search, and DuckDuckGo otherwise (ADR-0125).
func StoredKeySearch() do.Provider[web.Searcher] {
	return func(i do.Injector) (web.Searcher, error) {
		name := do.MustInvoke[Bootstrap](i).Settings.Agent.Search.BraveKey.Name()
		store := do.MustInvoke[*vault.Vault](i).Source(secrets.ScopeNode)
		return web.NewAuto(func() (string, error) { return store.Secret(name) }, do.MustInvokeNamed[web.Searcher](i, searchDuckDuckGo)), nil
	}
}

// DuckDuckGoSearch provides the key-free backend.
func DuckDuckGoSearch() do.Provider[web.Searcher] {
	return func(do.Injector) (web.Searcher, error) { return web.NewDuckDuckGo(), nil }
}

// Reading is the tools that read outside content for the agent: web.fetch
// and file.read always, file.look when the vision purpose lists a model,
// web.search when a backend is on.
type Reading struct {
	Tools []tool.Handler
}

// Read provides the reading tools. The search backend is Brave with a key
// read at start, else the one that looks for the key in the store at each
// search; agent.search.mode: off leaves web.search out.
func Read() do.Provider[Reading] {
	return func(i do.Injector) (Reading, error) {
		b := do.MustInvoke[Bootstrap](i)
		store, pdfs := do.MustInvoke[*files.Store](i), do.MustInvoke[*pdf.Reader](i)
		tools := []tool.Handler{builtin.NewWebFetch(do.MustInvoke[*web.Fetcher](i)), builtin.NewFileRead(store, builtin.WithPDFText(pdfs))}
		if visionOn(b) {
			tools = append(tools, builtin.NewFileLook(store, do.MustInvoke[*vision.Looker](i), builtin.WithPDFPages(pdfs)))
		}
		if b.Agent.SearchOff {
			return Reading{Tools: tools}, nil
		}
		backend := searchStoredKey
		if b.Agent.BraveKey != "" {
			backend = searchBrave
		}
		return Reading{Tools: append(tools, builtin.NewWebSearch(do.MustInvokeNamed[web.Searcher](i, backend)))}, nil
	}
}

// visionOn reports whether the vision purpose lists a model, so file.look
// is offered and a photo's note gives its id (ADR-0120).
func visionOn(b Bootstrap) bool { return b.Agent.Models != nil && b.Agent.Models.VisionOn() }

// Looker provides file.look's vision calls over the router's models.
func Looker() do.Provider[*vision.Looker] {
	return func(i do.Injector) (*vision.Looker, error) {
		return vision.New(do.MustInvoke[router.Router](i), do.MustInvoke[map[string]provider.Provider](i),
			vision.WithLogger(do.MustInvoke[*slog.Logger](i))), nil
	}
}

// PDFs provides the reading of sent PDFs with poppler, on lent copies, in
// the command sandbox (ADR-0122).
func PDFs() do.Provider[*pdf.Reader] {
	return func(i do.Injector) (*pdf.Reader, error) {
		return pdf.New(do.MustInvoke[*files.Lender](i), do.MustInvoke[*sandbox.Sandbox](i)), nil
	}
}
