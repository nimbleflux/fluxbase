package api

import (
	"context"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/nimbleflux/fluxbase/internal/auth"
	"github.com/nimbleflux/fluxbase/internal/logging"
	"github.com/nimbleflux/fluxbase/internal/observability"
	"github.com/nimbleflux/fluxbase/internal/rpc"
)

type RPCModule struct {
	Handlers *RPCHandlers
}

func (m *RPCModule) Name() string { return "rpc" }

func (m *RPCModule) Init(ctx context.Context, registry *ServiceRegistry) error {
	m.Handlers = &RPCHandlers{}
	cfg := registry.Config
	db := registry.DB

	if !cfg.RPC.Enabled {
		return nil
	}

	authService := GetService[*auth.Service](registry)
	loggingService := GetService[*logging.Service](registry)

	rpcStorage := rpc.NewStorage(db)

	// RPC executions run in-process; rows left pending/running by a previous
	// process (restart, crash, node reboot) would show as running forever.
	// Reap them at boot — best-effort: a reaper failure must not block RPC
	// startup. The grace window spares rows another replica just created.
	if reaped, err := rpcStorage.ReapInterruptedExecutions(ctx, 60*time.Second); err != nil {
		log.Error().Err(err).Msg("Failed to reap interrupted RPC executions")
	} else if reaped > 0 {
		log.Warn().Int64("count", reaped).Msg("Reaped RPC executions left pending/running by a previous process")
	}

	rpcLoader := rpc.NewLoader(cfg.RPC.ProceduresDir)
	rpcMetrics := observability.NewMetrics()
	rpcHandler := rpc.NewHandler(db, rpcStorage, rpcLoader, rpcMetrics, &cfg.RPC, authService, loggingService, cfg)

	rpcScheduler := rpc.NewScheduler(rpcStorage, rpcHandler.GetExecutor())
	rpcHandler.SetScheduler(rpcScheduler)

	m.Handlers = &RPCHandlers{
		Handler:   rpcHandler,
		Scheduler: rpcScheduler,
	}

	registry.Register(rpcHandler)
	registry.Register(rpcScheduler)

	log.Info().
		Str("procedures_dir", cfg.RPC.ProceduresDir).
		Bool("auto_load", cfg.RPC.AutoLoadOnBoot).
		Msg("RPC components initialized")
	return nil
}

func (m *RPCModule) Shutdown(ctx context.Context) error {
	if m.Handlers != nil {
		if m.Handlers.Scheduler != nil {
			m.Handlers.Scheduler.Stop()
		}
		if m.Handlers.Handler != nil {
			m.Handlers.Handler.GetExecutor().Stop()
		}
	}
	return nil
}
