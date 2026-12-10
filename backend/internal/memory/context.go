package memory

import (
	"context"
	"sync"
)

// Holder is the reader's rules as one turn sees them, read once at its top.
// It travels on the context the way the usage meter does. A rule said in the
// turn is only offered, never kept mid-turn, so the rows stay what was read.
//
// A nil holder on the context means memory is off for the deployment: the
// understanding step then asks for no directive and the answer gets no block.
type Holder struct {
	mu   sync.Mutex
	rows []Row
}

// NewHolder wraps the rows read at the top of a turn.
func NewHolder(rows []Row) *Holder {
	return &Holder{rows: rows}
}

// Rows is a copy of the current rules. Nil on a nil holder.
func (h *Holder) Rows() []Row {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Row, len(h.rows))
	copy(out, h.rows)
	return out
}

type holderKey struct{}

// With attaches the holder to the context.
func With(ctx context.Context, h *Holder) context.Context {
	return context.WithValue(ctx, holderKey{}, h)
}

// From returns the holder on the context, or nil when memory is off.
func From(ctx context.Context) *Holder {
	h, _ := ctx.Value(holderKey{}).(*Holder)
	return h
}
