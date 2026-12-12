package config

import (
	"github.com/igorrius/ganglion/agent"
	"github.com/igorrius/ganglion/bus/natsbus"
	"github.com/igorrius/ganglion/edge"
	"time"

	"github.com/igorrius/ganglion/backup"
	"github.com/igorrius/ganglion/host"
	bgjobs "github.com/igorrius/ganglion/jobs"
	"github.com/igorrius/ganglion/mcpadmin"
	"github.com/igorrius/ganglion/modhost"
	"github.com/igorrius/ganglion/modstore"
	"github.com/igorrius/ganglion/queue/sqlqueue"
	"github.com/igorrius/ganglion/sandbox"
	"github.com/igorrius/ganglion/schedule"
	"github.com/igorrius/ganglion/secrets/vault"
	"github.com/igorrius/ganglion/skills"
	"github.com/igorrius/ganglion/status"
	"github.com/igorrius/ganglion/status/proc"
	"github.com/igorrius/ganglion/transport/telegram"
	"github.com/igorrius/ganglion/turns"
	"github.com/igorrius/ganglion/update"
	"github.com/samber/do/v2"
)

// StatusSources provides the components /status asks (R-OBS-11): each part
// that is on adds its own.
func StatusSources() do.Provider[[]status.Source] {
	return func(i do.Injector) ([]status.Source, error) {
		b, start := do.MustInvoke[Bootstrap](i), time.Time(do.MustInvoke[ProcessStart](i))
		sk := do.MustInvoke[Skilled](i)
		sources := []status.Source{
			proc.New(start, proc.Files{DB: b.DB, Logs: b.LogDir}),
			do.MustInvoke[*turns.Log](i),
			do.MustInvoke[*sqlqueue.Queue](i),
			skills.Refused{Problems: sk.Problems, Loaded: len(sk.Set.Names()), Since: start},
			do.MustInvoke[*modstore.Store](i),
			do.MustInvoke[*modhost.Host](i),
			do.MustInvoke[*vault.Vault](i),
			do.MustInvoke[*mcpadmin.Admin](i),
			do.MustInvoke[*backup.Status](i),
			do.MustInvoke[*natsbus.Bus](i),
			do.MustInvoke[*edge.Collector](i),
			do.MustInvoke[*schedule.Scheduler](i),
			do.MustInvoke[*sandbox.Sandbox](i),
			do.MustInvoke[*host.Switch](i),
			do.MustInvoke[*bgjobs.Registry](i),
		}
		if u, ok := do.MustInvoke[agent.Updater](i).(*update.Updater); ok {
			sources = append(sources, update.ImageSource{U: u})
		}
		if do.MustInvoke[Remembering](i).On && !b.Agent.Memory.Review {
			sources = append(sources, agent.ReviewOff{})
		}
		return append(sources, do.MustInvoke[Watched](i)...), nil
	}
}

// Watched are the status sources of the transports that are on.
type Watched []status.Source

// TransportWatch provides the transports' status sources.
func TransportWatch() do.Provider[Watched] {
	return choose[Watched](telegramOn, watchTelegram, watchNone)
}

// TelegramWatch provides Telegram's polling health as a status source.
func TelegramWatch() do.Provider[Watched] {
	return func(i do.Injector) (Watched, error) { return Watched{do.MustInvoke[*telegram.Health](i)}, nil }
}
