package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

type checkinRepository struct{ client *dbent.Client }

func NewCheckinRepository(client *dbent.Client) service.CheckinRepository {
	return &checkinRepository{client: client}
}

func (r *checkinRepository) UserState(ctx context.Context, userID int64, lock bool) (service.CheckinUserState, error) {
	var state service.CheckinUserState
	query := `SELECT balance > 0, transaction_timestamp(), clock_timestamp()
 FROM users WHERE id=$1 AND deleted_at IS NULL AND status='active'`
	client := clientFromContext(ctx, r.client)
	if lock {
		// 等待行锁完成后再取得业务时间，跨日请求使用取锁后的日期。
		var id int64
		err := scanSingleRow(ctx, client, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, []any{userID}, &id)
		if errors.Is(err, sql.ErrNoRows) {
			return state, service.ErrUserNotFound
		}
		if err != nil {
			return state, err
		}
	}
	err := scanSingleRow(ctx, client, query, []any{userID}, &state.BalancePositive, &state.StartedAt, &state.Now)
	if errors.Is(err, sql.ErrNoRows) {
		return state, service.ErrUserNotFound
	}
	return state, err
}

func (r *checkinRepository) RewardOn(ctx context.Context, userID int64, date string) (*service.CheckinReward, error) {
	var reward service.CheckinReward
	err := scanSingleRow(ctx, clientFromContext(ctx, r.client), `SELECT id,amount_cents,expires_at,claimed_at
 FROM user_checkin_rewards WHERE user_id=$1 AND checkin_date=$2`, []any{userID, date}, &reward.ID, &reward.AmountCents, &reward.ExpiresAt, &reward.ClaimedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &reward, nil
}

func (r *checkinRepository) MonthlyTotal(ctx context.Context, userID int64, now time.Time) (int64, error) {
	var amount int64
	err := scanSingleRow(ctx, clientFromContext(ctx, r.client), `SELECT COALESCE(sum(amount_cents),0)
 FROM user_checkin_rewards WHERE user_id=$1 AND checkin_month=$2`, []any{userID, now.Format("2006-01") + "-01"}, &amount)
	return amount, err
}

func (r *checkinRepository) Pending(ctx context.Context, userID int64, now time.Time) ([]service.CheckinReward, error) {
	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, `SELECT id,amount_cents,expires_at
 FROM user_checkin_rewards WHERE user_id=$1 AND claimed_at IS NULL AND expires_at>$2
 ORDER BY expires_at,id`, userID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	rewards := []service.CheckinReward{}
	for rows.Next() {
		var reward service.CheckinReward
		if err := rows.Scan(&reward.ID, &reward.AmountCents, &reward.ExpiresAt); err != nil {
			return nil, err
		}
		rewards = append(rewards, reward)
	}
	return rewards, rows.Err()
}

func (r *checkinRepository) InsertReward(ctx context.Context, userID, tierID int64, now time.Time, reward *service.CheckinReward) error {
	return scanSingleRow(ctx, clientFromContext(ctx, r.client), `INSERT INTO user_checkin_rewards
 (user_id,tier_id,checkin_date,amount_cents,signed_at,expires_at)
 VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (user_id,checkin_date) DO NOTHING RETURNING id`,
		[]any{userID, tierID, now.Format(time.DateOnly), reward.AmountCents, now, reward.ExpiresAt}, &reward.ID)
}

func (r *checkinRepository) MarkClaimed(ctx context.Context, userID int64, now time.Time, ids []int64) error {
	result, err := clientFromContext(ctx, r.client).ExecContext(ctx, `UPDATE user_checkin_rewards SET claimed_at=$2
 WHERE user_id=$1 AND claimed_at IS NULL AND expires_at>$2 AND id=ANY($3)`, userID, now, pq.Array(ids))
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != int64(len(ids)) {
		return fmt.Errorf("checkin claim expected %d rows, updated %d", len(ids), count)
	}
	return nil
}

type checkinCredit struct {
	redeem    bool
	remaining decimal.Decimal
	start     time.Time
	expires   sql.NullTime
}

// HasRedeem 按日结的批次顺序在事务快照内分配尚未结算的用量。
// 各批次从创建日与已结算日次日两者中较晚的一天起参与分配。
func (r *checkinRepository) HasRedeem(ctx context.Context, userID int64, now time.Time) (bool, error) {
	client := clientFromContext(ctx, r.client)
	zone := time.Local.String()
	if zone == "Local" {
		// 系统默认时区由本地时间的 UTC 偏移量表示，PostgreSQL 的 POSIX 标记使用反向符号。
		_, offset := now.Local().Zone()
		sign := "-"
		if offset < 0 {
			sign = "+"
			offset = -offset
		}
		zone = fmt.Sprintf("UTC%s%d:%02d", sign, offset/3600, offset%3600/60)
	}
	rows, err := client.QueryContext(ctx, `SELECT source_type='redeem', remaining_amount, expires_at,
		created_at, settled_until_date::text
		FROM user_balance_credits WHERE user_id=$1 AND status='active' AND remaining_amount>0
		ORDER BY expires_at ASC NULLS LAST,id`, userID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var credits []checkinCredit
	earliest := now
	hasRedeem := false
	for rows.Next() {
		var c checkinCredit
		var created time.Time
		var settled sql.NullString
		if err := rows.Scan(&c.redeem, &c.remaining, &c.expires, &created, &settled); err != nil {
			return false, err
		}
		if created.After(now) {
			return false, errors.New("checkin credit created after eligibility snapshot")
		}
		// 现有日结包含恰好在结算窗口结束时创建的批次。
		year, month, day := created.Local().Add(-time.Microsecond).Date()
		c.start = time.Date(year, month, day, 0, 0, 0, 0, time.Local)
		if settled.Valid {
			watermark, err := time.ParseInLocation(time.DateOnly, settled.String, time.Local)
			if err != nil {
				return false, err
			}
			if watermark.Before(c.start) || watermark.AddDate(0, 0, 1).After(now) {
				return false, errors.New("inconsistent checkin settlement date")
			}
			c.start = watermark.AddDate(0, 0, 1)
		}
		if c.start.Before(earliest) {
			earliest = c.start
		}
		if c.redeem && (!c.expires.Valid || c.expires.Time.After(now)) {
			hasRedeem = true
		}
		credits = append(credits, c)
	}
	if err := rows.Err(); err != nil || !hasRedeem {
		return false, err
	}
	usage, err := client.QueryContext(ctx, `SELECT (created_at AT TIME ZONE $4)::date::text AS day, SUM(actual_cost)
 FROM usage_logs WHERE user_id=$1 AND billing_type=0 AND actual_cost>0 AND created_at >= $2 AND created_at <= $3
 GROUP BY day ORDER BY day`, userID, earliest, now, zone)
	if err != nil {
		return false, err
	}
	defer usage.Close()
	for usage.Next() {
		var date string
		var cost decimal.Decimal
		if err := usage.Scan(&date, &cost); err != nil {
			return false, err
		}
		day, err := time.ParseInLocation(time.DateOnly, date, time.Local)
		if err != nil {
			return false, err
		}
		for i := range credits {
			credit := &credits[i]
			if !cost.IsPositive() {
				break
			}
			if day.Before(credit.start) || (credit.expires.Valid && !credit.expires.Time.After(day)) {
				continue
			}
			amount := decimal.Min(credit.remaining, cost)
			// 每日分摊完成后按余额批次 DECIMAL(20,8) 的存储精度记账。
			credit.remaining = credit.remaining.Sub(amount).Round(8)
			cost = cost.Sub(amount)
		}
	}
	if err := usage.Err(); err != nil {
		return false, err
	}
	for _, credit := range credits {
		if credit.redeem && credit.remaining.IsPositive() && (!credit.expires.Valid || credit.expires.Time.After(now)) {
			return true, nil
		}
	}
	return false, nil
}
