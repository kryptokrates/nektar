//go:build !zk

package zk

import "path/filepath"

// BuiltWithZK reports whether the binary was compiled with `-tags zk` (gnark BN254 proving support).
const BuiltWithZK = false

// Engine is a zero-dependency fail-closed stub in default builds compiled without `-tags zk`.
type Engine struct {
	cfg EngineConfig
}

// NewEngine returns a fail-closed disabled ZK engine stub in default builds without `-tags zk`.
func NewEngine(cfg EngineConfig) *Engine {
	return &Engine{cfg: cfg}
}

// Enabled always returns false in default builds compiled without `-tags zk`.
func (*Engine) Enabled() bool { return false }

// SetEnabled is a no-op in default builds compiled without `-tags zk` (proving fails closed).
func (*Engine) SetEnabled(bool) {}

// Status reports disabled experimental ZK readiness in default builds without `-tags zk`.
func (e *Engine) Status() Status {
	if e == nil {
		return Status{Experimental: true}
	}
	cacheDir := ""
	if e.cfg.DataDir != "" && e.cfg.DataDir != ":memory:" {
		cacheDir = filepath.Join(e.cfg.DataDir, "zk")
	}
	return Status{
		Network:      e.cfg.Network,
		Enabled:      false,
		Experimental: true,
		CacheDir:     cacheDir,
	}
}
