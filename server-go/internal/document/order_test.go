package document

import (
	"testing"

	"github.com/Deln0r/ygo"
)

// TestOutOfOrderApply documents the ygo vs yjs divergence discovered in
// the PoC: yjs parks updates referencing missing structs in
// pendingStructs (edit silently lost); ygo integrates them. This is what
// makes the Go server's persistence replay preserve edits that follow a
// lost disconnected edit, while Node's yjs-based server would drop them.
func TestOutOfOrderApply(t *testing.T) {
	// Build a source doc with two sequential inserts; capture the
	// INCREMENTAL update for each transaction (the yjs-event equivalent).
	src := ygo.NewDoc()
	txt := ygo.NewText(src, "content")

	txn := src.WriteTxn()
	_ = txt.Insert(txn, 0, "first")
	txn.Commit()
	sv1 := ygo.EncodeStateVector(src)
	upd1, _ := ygo.EncodeDiff(src, nil) // full state after tx 1

	txn = src.WriteTxn()
	_ = txt.Insert(txn, 5, "second")
	txn.Commit()
	upd2, _ := ygo.EncodeDiff(src, sv1) // incremental event for tx 2 only

	// Apply ONLY the second transaction's incremental update to a fresh
	// doc — it references structs from upd1 that are missing. yjs parks
	// this in pendingStructs; ygo integrates it.
	d := ygo.NewDoc()
	if err := ygo.ApplyUpdate(d, upd2); err != nil {
		t.Fatalf("apply out-of-order update: %v", err)
	}
	got := ygo.NewText(d, "content").String()
	t.Logf("out-of-order incremental apply result: %q", got)
	if got != "firstsecond" {
		t.Fatalf("ygo did not integrate the out-of-order update (got %q); divergence from expected behavior", got)
	}

	// Full convergence: apply upd1 afterwards and verify the final state
	// matches the source byte-for-byte.
	if err := ygo.ApplyUpdate(d, upd1); err != nil {
		t.Fatalf("apply trailing update: %v", err)
	}
	if a, b := ygo.EncodeStateAsUpdate(d), ygo.EncodeStateAsUpdate(src); string(a) != string(b) {
		t.Fatalf("state mismatch after convergence:\n got %x\nwant %x", a, b)
	}
	t.Log("converged state byte-identical after full replay")
}
