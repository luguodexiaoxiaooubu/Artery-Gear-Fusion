package main

import (
	"context"

	"server/apprun"
	"server/gm"
	"server/network"
	"server/storage"
)

// ServerRuntimeInfo reports the actual bound endpoints once RunServer finishes startup.
type ServerRuntimeInfo = apprun.ServerRuntimeInfo

// RunOptions controls RunServer lifecycle and integration hooks (desktop CLI, Android JNI, tests).
type RunOptions = apprun.RunOptions

// RunServer initializes logging, storage, configs, TCP/HTTP/GM listeners, blocks until ctx is
// cancelled, and then drains every listener and flushes SQLite cleanly without calling os.Exit.
func RunServer(ctx context.Context, opts RunOptions) error {
	return apprun.RunServer(ctx, opts)
}

func resolveAllowTCPPortFallbackForOS(opts RunOptions, goos string) bool {
	return apprun.ResolveAllowTCPPortFallbackForOS(opts, goos)
}

func parseGoMemLimitBytes(raw string) (int64, bool) {
	return apprun.ParseGoMemLimitBytes(raw)
}

func resolveGMDataDirsWith(envData, exePath, cwd string) (gmDataDir, gmIconDir string) {
	return apprun.ResolveGMDataDirsWith(envData, exePath, cwd)
}

func buildGMRuntimeStats(store *storage.Store, tcpServer *network.TCPServer) gm.RuntimeStatsSnapshot {
	return apprun.BuildGMRuntimeStats(store, tcpServer)
}
