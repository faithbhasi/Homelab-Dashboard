package checks

import "context"

type ctxKey int

const (
	keyFresh ctxKey = iota
	keyLive
)

// WithFresh marks a check that must not use cached registry answers (tag lists). It is used right
// after an update, when yesterday's answer is exactly what must not be trusted.
func WithFresh(ctx context.Context) context.Context { return context.WithValue(ctx, keyFresh, true) }

// Fresh reports whether ctx came from WithFresh.
func Fresh(ctx context.Context) bool { v, _ := ctx.Value(keyFresh).(bool); return v }

// WithLive marks a live-status poll: state, CPU, memory and uptime only, with no registry lookups and
// no package lists, so it is cheap enough to run every minute.
func WithLive(ctx context.Context) context.Context { return context.WithValue(ctx, keyLive, true) }

// Live reports whether ctx came from WithLive.
func Live(ctx context.Context) bool { v, _ := ctx.Value(keyLive).(bool); return v }
