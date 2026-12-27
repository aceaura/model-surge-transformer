package codec

import (
	"strings"
	"testing"
)

// TestNoteCollectorNeverSwallowsLossWithInfo 钉住 F-05c：同一 field 上的
// rewrite（info）与 drop（loss）无论写入顺序如何都必须同时保留。
func TestNoteCollectorNeverSwallowsLossWithInfo(t *testing.T) {
	for _, order := range []string{"info-first", "loss-first"} {
		t.Run(order, func(t *testing.T) {
			c := &noteCollector{name: "test"}
			infoFn := func() { c.rewrite("tool schema", "schema declares no top-level type, filled in as an object") }
			lossFn := func() { c.drop("tool schema", "schema keywords not in this protocol's dialect: not") }
			if order == "info-first" {
				infoFn()
				lossFn()
			} else {
				lossFn()
				infoFn()
			}
			// 重复一次相同注记验证幂等去重仍然生效。
			infoFn()
			lossFn()

			notes := c.notes()
			if len(notes) != 2 {
				t.Fatalf("expected 2 distinct notes, got %d: %v", len(notes), notes)
			}
			var sawInfo, sawLoss bool
			for _, n := range notes {
				if strings.HasPrefix(n, "rewrote tool schema") {
					sawInfo = true
				}
				if strings.HasPrefix(n, "dropped tool schema") {
					sawLoss = true
				}
			}
			if !sawInfo || !sawLoss {
				t.Fatalf("missing info or loss note: %v", notes)
			}
			diags := DiagnosticsFromNotes(notes, "a", "b", StageEncodeRequest)
			if !HasLoss(diags) {
				t.Fatalf("HasLoss false despite retained drop note: %+v", diags)
			}
		})
	}
}
