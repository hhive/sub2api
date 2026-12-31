//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type checkinCacheFailure struct {
	BillingCache
	attempts   int
	first      context.Context
	secondLive bool
}

func (c *checkinCacheFailure) InvalidateUserBalance(ctx context.Context, _ int64) error {
	c.attempts++
	if c.attempts == 1 {
		c.first = ctx
	} else {
		c.secondLive = ctx.Err() == nil && c.first.Err() != nil
	}
	return errors.New("injected cache error")
}

func TestCheckinCacheFailureBounded(t *testing.T) {
	cache := &checkinCacheFailure{}
	svc := CheckinService{tiers: &UserTierService{billingCacheService: &BillingCacheService{cache: cache}}}
	svc.invalidate(context.Background(), 1)
	require.Equal(t, 2, cache.attempts)
	require.True(t, cache.secondLive)
}

func TestCheckinLimits(t *testing.T) {
	cfg := CheckinConfig{Enabled: true, MinCents: 10, MaxCents: 80, MonthlyCapCents: 320, ValidityDays: 3}
	require.NoError(t, cfg.validate())
	for _, tt := range []struct {
		date          string
		issued, upper int64
	}{
		{"2026-02-01", 0, 50}, {"2028-02-01", 0, 40}, {"2026-04-01", 0, 30}, {"2026-12-01", 0, 20},
		{"2026-12-31", 0, 80}, {"2026-12-31", 300, 20}, {"2026-12-29", 305, 10},
		{"2026-12-30", 310, 10}, {"2026-12-31", 311, 0}, {"2026-12-31", 330, 0},
	} {
		day, err := time.ParseInLocation(time.DateOnly, tt.date, checkinZone)
		require.NoError(t, err)
		require.Equal(t, tt.upper, cfg.upperBound(day, tt.issued))
	}
	for _, mutate := range []func(*CheckinConfig){
		func(c *CheckinConfig) { c.MinCents = 0 }, func(c *CheckinConfig) { c.MaxCents = 9 },
		func(c *CheckinConfig) { c.MaxCents = 321 }, func(c *CheckinConfig) { c.MonthlyCapCents = 309 },
		func(c *CheckinConfig) { c.MonthlyCapCents = 1000000001 }, func(c *CheckinConfig) { c.ValidityDays = 36501 },
		func(c *CheckinConfig) { c.ValidityDays = 0 },
	} {
		invalid := cfg
		mutate(&invalid)
		require.Error(t, invalid.validate())
	}
}

func TestCheckinDay(t *testing.T) {
	midnight := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC).In(checkinZone)
	require.Equal(t, "2027-01-01", midnight.Format(time.DateOnly))
	require.Equal(t, "2026-12-31", midnight.Add(-time.Second).Format(time.DateOnly))
	cfg := CheckinConfig{Enabled: true, MinCents: 1, MaxCents: 1, MonthlyCapCents: 31, ValidityDays: 36500}
	reward, err := cfg.draw(midnight, 0)
	require.NoError(t, err)
	require.Equal(t, int64(1), reward.AmountCents)
	require.Equal(t, 36500*24*time.Hour, reward.ExpiresAt.Sub(midnight))
	_, err = cfg.draw(midnight, 31)
	require.ErrorIs(t, err, ErrCheckinLimit)
}
