package service

import (
	"context"
	"crypto/rand"
	"math/big"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const BalanceCreditSourceCheckin = "checkin"

var (
	checkinZone           = time.FixedZone("Asia/Shanghai", 8*60*60)
	ErrCheckinLimit       = infraerrors.Conflict("CHECKIN_LIMIT", "本月已获取最大额度，下月再来")
	ErrCheckinClosed      = infraerrors.Conflict("CHECKIN_CLOSED", "当前等级暂未开放签到")
	ErrCheckinDate        = infraerrors.Conflict("CHECKIN_DATE_CHANGED", "签到日期已更新，请刷新后重新签到")
	ErrCheckinInvalidDate = infraerrors.BadRequest("CHECKIN_INVALID_DATE", "签到日期无效")
	ErrCheckinConfig      = infraerrors.BadRequest("CHECKIN_INVALID_CONFIG", "签到配置无效")
	ErrCheckinRedeem      = infraerrors.Conflict("CHECKIN_REDEEM_REQUIRED", "有可用兑换额度后才能领取")
	ErrCheckinUnavailable = infraerrors.ServiceUnavailable("CHECKIN_UNAVAILABLE", "签到服务暂不可用，请稍后重试")
)

type CheckinConfig struct {
	Enabled         bool  `json:"enabled"`
	MinCents        int64 `json:"min_cents"`
	MaxCents        int64 `json:"max_cents"`
	MonthlyCapCents int64 `json:"monthly_cap_cents"`
	ValidityDays    int   `json:"validity_days"`
}

func (c CheckinConfig) validate() error {
	if c == (CheckinConfig{}) {
		return nil
	}
	if c.MinCents < 1 || c.MinCents > c.MaxCents || c.MaxCents > c.MonthlyCapCents ||
		c.MonthlyCapCents > 1_000_000_000 || c.MinCents*31 > c.MonthlyCapCents ||
		c.ValidityDays < 1 || c.ValidityDays > 36500 {
		return ErrCheckinConfig
	}
	return nil
}

// 月中下调预算仍够一次签到时，发放当次最低额。
func (c CheckinConfig) upperBound(day time.Time, issued int64) int64 {
	left := c.MonthlyCapCents - issued
	if left < c.MinCents {
		return 0
	}
	last := time.Date(day.Year(), day.Month()+1, 0, 0, 0, 0, 0, checkinZone)
	reserve := int64(last.Day()-day.Day()) * c.MinCents
	if left-reserve < c.MinCents {
		return c.MinCents
	}
	return min(c.MaxCents, left-reserve)
}

func (c CheckinConfig) draw(now time.Time, issued int64) (CheckinReward, error) {
	upper := c.upperBound(now, issued)
	if upper == 0 {
		return CheckinReward{}, ErrCheckinLimit
	}
	offset, err := rand.Int(rand.Reader, big.NewInt(upper-c.MinCents+1))
	if err != nil {
		return CheckinReward{}, err
	}
	return CheckinReward{AmountCents: c.MinCents + offset.Int64(), ExpiresAt: now.Add(time.Duration(c.ValidityDays) * 24 * time.Hour)}, nil
}

type CheckinReward struct {
	ID          int64      `json:"id"`
	AmountCents int64      `json:"amount_cents"`
	ExpiresAt   time.Time  `json:"expires_at"`
	ClaimedAt   *time.Time `json:"claimed_at,omitempty"`
}

type CheckinStatus struct {
	Date          string          `json:"checkin_date"`
	Today         *CheckinReward  `json:"today"`
	MonthlyCents  int64           `json:"monthly_cents"`
	Pending       []CheckinReward `json:"pending"`
	BlockedReason string          `json:"blocked_reason,omitempty"`
}

type CheckinClaim struct {
	Count       int             `json:"count"`
	AmountCents int64           `json:"amount_cents"`
	Pending     []CheckinReward `json:"pending"`
}

type CheckinRepository interface {
	UserState(ctx context.Context, userID int64, lock bool) (CheckinUserState, error)
	RewardOn(ctx context.Context, userID int64, date string) (*CheckinReward, error)
	MonthlyTotal(ctx context.Context, userID int64, now time.Time) (int64, error)
	Pending(ctx context.Context, userID int64, now time.Time) ([]CheckinReward, error)
	InsertReward(ctx context.Context, userID, tierID int64, now time.Time, reward *CheckinReward) error
	MarkClaimed(ctx context.Context, userID int64, now time.Time, ids []int64) error
	HasRedeem(ctx context.Context, userID int64, now time.Time) (bool, error)
}

type CheckinUserState struct {
	BalancePositive bool
	StartedAt       time.Time
	Now             time.Time
}
