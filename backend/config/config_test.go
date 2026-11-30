package config

import (
	"testing"
	"time"
)

func TestLoadRequiresKeys(t *testing.T) {
	t.Setenv("MST_ADMIN_KEY", "")
	t.Setenv("MST_PG_DSN", "")
	if _, err := Load(); err == nil {
		t.Fatal("missing keys must fail startup")
	}
	t.Setenv("MST_ADMIN_KEY", "k")
	if _, err := Load(); err == nil {
		t.Fatal("missing DSN must fail startup")
	}
}

func TestLoadDefaults(t *testing.T) {
	t.Setenv("MST_ADMIN_KEY", "k")
	t.Setenv("MST_PG_DSN", "postgres://x")
	t.Setenv("MST_LISTEN", "")
	t.Setenv("MST_MATRIX_TIMEOUT", "")
	c, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if c.Listen != ":12348" || c.MatrixTimeout != 120*time.Second || c.DryRunMaxBody != 4<<20 {
		t.Fatalf("defaults wrong: %+v", c)
	}
}

func TestLoadOverrides(t *testing.T) {
	t.Setenv("MST_ADMIN_KEY", "k")
	t.Setenv("MST_PG_DSN", "postgres://x")
	t.Setenv("MST_LISTEN", ":9999")
	t.Setenv("MST_MATRIX_TIMEOUT", "5s")
	t.Setenv("MST_DRYRUN_MAX_BODY", "1024")
	c, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if c.Listen != ":9999" || c.MatrixTimeout != 5*time.Second || c.DryRunMaxBody != 1024 {
		t.Fatalf("overrides wrong: %+v", c)
	}
}