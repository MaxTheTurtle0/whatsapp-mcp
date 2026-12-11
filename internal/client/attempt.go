package client

import (
	"context"
	"time"

	"go.mau.fi/whatsmeow"
)

// Attempt distinguishes preflight refusals from ambiguous transport failures.
// Each context is scoped to one synchronous tool call.
type Attempt struct {
	// Reserve must persist the outbound ID before transport I/O.
	Reserve    func(string) error
	Dispatched bool
	ID         string
	Retry      time.Duration
}
type attemptKey struct{}

func WithAttempt(ctx context.Context, a *Attempt) context.Context {
	return context.WithValue(ctx, attemptKey{}, a)
}
func attempt(ctx context.Context) *Attempt {
	if a, ok := ctx.Value(attemptKey{}).(*Attempt); ok {
		return a
	}
	return &Attempt{}
}

// prepareSend lets the managed server identify echoes even when an
// acknowledgement is lost. Standalone callers keep the library default.
func prepareSend(ctx context.Context, wa *whatsmeow.Client) (whatsmeow.SendRequestExtra, error) {
	a := attempt(ctx)
	var extra whatsmeow.SendRequestExtra
	if a.Reserve != nil {
		extra.ID = wa.GenerateMessageID()
		if err := a.Reserve(extra.ID); err != nil {
			return extra, err
		}
	}
	a.Dispatched = true
	return extra, nil
}
