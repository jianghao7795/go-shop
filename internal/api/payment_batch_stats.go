package api

import (
	"context"
	"shop/internal/logx"
	"time"
)

type paymentBatchStats struct {
	Selected     int
	FetchTime    time.Duration
	OldestAge    *time.Duration
	GatewayTime  time.Duration
	GatewayCalls int
}

func (s paymentBatchStats) log(cursor uint) {
	event := logx.L().Info().Uint("cursor", cursor).Int("selected", s.Selected).
		Float64("batch_fetch_ms", s.FetchTime.Seconds()*1000).
		Int("gateway_calls", s.GatewayCalls).Float64("gateway_ms", s.GatewayTime.Seconds()*1000)
	if s.OldestAge != nil {
		event.Float64("oldest_pending_age_s", s.OldestAge.Seconds())
	}
	event.Msg("payment reconciliation batch")
}

// Preserve optional Close support when collecting gateway-only wall time.
func (s *paymentBatchStats) measure(payer alipayPayer) alipayPayer {
	if payer == nil {
		return nil
	}
	timed := timedReconcilePayer{alipayPayer: payer, stats: s}
	if closer, ok := payer.(alipayCloser); ok {
		return timedReconcileCloser{timed, closer}
	}
	return timed
}

type timedReconcilePayer struct {
	alipayPayer
	stats *paymentBatchStats
}

func (p timedReconcilePayer) Query(ctx context.Context, order string) (string, string, string, error) {
	started := time.Now()
	defer p.stats.recordCall(started)
	return p.alipayPayer.Query(ctx, order)
}

type timedReconcileCloser struct {
	timedReconcilePayer
	closer alipayCloser
}

func (p timedReconcileCloser) Close(ctx context.Context, order string) error {
	started := time.Now()
	defer p.stats.recordCall(started)
	return p.closer.Close(ctx, order)
}

func (s *paymentBatchStats) recordCall(started time.Time) {
	s.GatewayCalls++
	s.GatewayTime += time.Since(started)
}
