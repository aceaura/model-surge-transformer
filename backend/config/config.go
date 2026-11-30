// Package config 解析 MST_ 环境变量。必填密钥缺失时启动即失败，
// 镜像 relay/upstream 的强制环境密钥约定。
package config

import (
	"fmt"
	"os"
	"time"
)

// Config 服务壳配置。内核不读本包（import 图门禁）。
type Config struct {
	AdminKey       string
	PGDSN          string
	Listen         string
	DryRunMaxBody  int
	MatrixTimeout  time.Duration
	DiagBatch      int
	DiagFlushEvery time.Duration
}

// Load 从环境读取配置；缺失必填项返回可定位错误。
func Load() (Config, error) {
	c := Config{
		AdminKey:       os.Getenv("MST_ADMIN_KEY"),
		PGDSN:          os.Getenv("MST_PG_DSN"),
		Listen:         envOr("MST_LISTEN", ":12348"),
		DryRunMaxBody:  envInt("MST_DRYRUN_MAX_BODY", 4<<20),
		MatrixTimeout:  envDur("MST_MATRIX_TIMEOUT", 120*time.Second),
		DiagBatch:      envInt("MST_DIAG_BATCH", 200),
		DiagFlushEvery: envDur("MST_DIAG_FLUSH_EVERY", 2*time.Second),
	}
	if c.AdminKey == "" {
		return Config{}, fmt.Errorf("config: MST_ADMIN_KEY is required")
	}
	if c.PGDSN == "" {
		return Config{}, fmt.Errorf("config: MST_PG_DSN is required")
	}
	if c.DryRunMaxBody <= 0 {
		return Config{}, fmt.Errorf("config: MST_DRYRUN_MAX_BODY must be positive")
	}
	return c, nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v := os.Getenv(k); v != "" {
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			return n
		}
	}
	return def
}

func envDur(k string, def time.Duration) time.Duration {
	if v := os.Getenv(k); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}