//go:build integration

package tierverify

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/server/routes"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type checkinFixture struct {
	client         *dbent.Client
	db             *sql.DB
	svc            *service.CheckinService
	credits        service.BalanceCreditRepository
	tiers          *service.UserTierService
	userID, tierID int64
	date           string
}

func checkinSetup(t *testing.T) checkinFixture {
	t.Helper()
	ctx := context.Background()
	db, client := openHarness(t)
	ddl, err := migrations.FS.ReadFile("255_user_checkin_rewards.sql")
	require.NoError(t, err)
	_, err = db.Exec(string(ddl))
	require.NoError(t, err)
	_, err = db.Exec("DELETE FROM settings WHERE key LIKE 'user_checkin_tier:%' OR key='user_tier_enabled'")
	require.NoError(t, err)
	_, err = db.Exec("INSERT INTO settings(key,value,updated_at) VALUES ('user_checkin_enabled','true',now()) ON CONFLICT(key) DO UPDATE SET value='true'")
	require.NoError(t, err)
	t.Cleanup(func() { db.Exec("DELETE FROM settings WHERE key='user_checkin_enabled'") })
	userID, groupID := seedUserAndGroup(t, db)
	tiers := newService(t, db, client)
	seedTiers(t, tiers, groupID)
	id := tierList(t, tiers)[0].ID
	svc := service.NewCheckinService(client, repository.NewCheckinRepository(client), tiers, repository.NewUserRepository(client, db))
	cfg, err := svc.GetTierConfig(ctx, id)
	require.NoError(t, err)
	require.False(t, cfg.Enabled)
	cfg = service.CheckinConfig{Enabled: true, MinCents: 100, MaxCents: 100, MonthlyCapCents: 3100, ValidityDays: 3}
	_, err = svc.SaveTierConfig(ctx, id, cfg)
	require.NoError(t, err)
	status, err := svc.GetStatus(ctx, userID)
	require.NoError(t, err)
	require.Empty(t, status.BlockedReason)
	return checkinFixture{client, db, svc, repository.NewBalanceCreditRepository(client, db), tiers, userID, id, status.Date}
}

func (f checkinFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	_, err := f.db.Exec(query, args...)
	require.NoError(t, err)
}

func (f checkinFixture) wallet(t *testing.T, amount float64, count int) {
	t.Helper()
	var balance, recharged float64
	var batches int
	require.NoError(t, f.db.QueryRow(`SELECT balance,total_recharged,
 (SELECT count(*) FROM user_balance_credits WHERE user_id=$1 AND source_type='checkin')
 FROM users WHERE id=$1`, f.userID).Scan(&balance, &recharged, &batches))
	require.Equal(t, amount, balance)
	require.Zero(t, recharged)
	require.Equal(t, count, batches)
}

func concurrentlyCheckin(t *testing.T, fn func() error) {
	t.Helper()
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for i := 0; i < cap(errs); i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- fn() }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
}

func TestCheckinAutoClaim(t *testing.T) {
	f := checkinSetup(t)
	ctx := context.Background()
	f.exec(t, "UPDATE users SET balance=2 WHERE id=$1", f.userID)
	concurrentlyCheckin(t, func() error {
		reward, err := f.svc.SignIn(ctx, f.userID, f.date)
		if err == nil && reward.ClaimedAt == nil {
			return fmt.Errorf("missing automatic claim")
		}
		return err
	})
	f.wallet(t, 3, 1)
	var matched bool
	require.NoError(t, f.db.QueryRow(`SELECT EXISTS(SELECT FROM user_checkin_rewards r JOIN user_balance_credits c
 ON c.source_id=r.id::text AND c.user_id=r.user_id AND c.source_type='checkin'
 WHERE r.user_id=$1 AND r.tier_id=$2 AND c.expires_at=r.expires_at AND r.expires_at-r.signed_at=interval '72 hours')`, f.userID, f.tierID).Scan(&matched))
	require.True(t, matched)
	status, err := f.svc.GetStatus(ctx, f.userID)
	require.NoError(t, err)
	require.Equal(t, int64(100), status.MonthlyCents)
	require.Empty(t, status.Pending)
	view, err := f.tiers.GetUserTierView(ctx, f.userID)
	require.NoError(t, err)
	require.Nil(t, view.CurrentTier)
}

func TestCheckinPendingAndRollback(t *testing.T) {
	f := checkinSetup(t)
	ctx := context.Background()
	f.exec(t, "UPDATE users SET balance=2 WHERE id=$1", f.userID)
	f.exec(t, "UPDATE user_balance_credits SET source_type='admin' WHERE user_id=$1", f.userID)
	concurrentlyCheckin(t, func() error { _, err := f.svc.SignIn(ctx, f.userID, f.date); return err })
	f.wallet(t, 2, 0)
	_, err := f.svc.ClaimPending(ctx, f.userID)
	require.ErrorIs(t, err, service.ErrCheckinRedeem)
	f.exec(t, `INSERT INTO user_checkin_rewards (user_id,tier_id,checkin_date,amount_cents,signed_at,expires_at)
 SELECT $1,$2,($3::date-days),50,($3::date-days)::timestamp AT TIME ZONE 'Asia/Shanghai',
 CASE WHEN days=2 THEN NOW() ELSE NOW()+interval '1 day' END FROM unnest(ARRAY[2,32]) days`, f.userID, f.tierID, f.date)
	f.exec(t, "UPDATE user_balance_credits SET source_type='redeem' WHERE user_id=$1", f.userID)
	f.exec(t, "INSERT INTO settings(key,value,updated_at) VALUES ('user_tier_enabled','false',now())")
	t.Cleanup(func() { f.db.Exec("DELETE FROM settings WHERE key='user_tier_enabled'") })
	f.exec(t, fmt.Sprintf(`ALTER TABLE user_balance_credits ADD CONSTRAINT checkin_failure_%d CHECK (user_id<>%d OR source_type<>'checkin' OR amount<>1)`, f.userID, f.userID))
	var logOutput strings.Builder
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	slog.SetDefault(slog.New(slog.NewTextHandler(&logOutput, nil)))
	_, err = f.svc.ClaimPending(ctx, f.userID)
	slog.SetDefault(previous)
	require.Error(t, err)
	f.wallet(t, 2, 0)
	status, err := f.svc.GetStatus(ctx, f.userID)
	require.NoError(t, err)
	require.Len(t, status.Pending, 2)
	require.Contains(t, logOutput.String(), "stage=create_credit")
	require.Contains(t, logOutput.String(), fmt.Sprintf("reward_id=%d", status.Today.ID))
	require.Contains(t, logOutput.String(), "reason=CHECKIN_UNAVAILABLE")
	require.NotContains(t, logOutput.String(), "checkin_failure_")
	f.exec(t, fmt.Sprintf("ALTER TABLE user_balance_credits DROP CONSTRAINT checkin_failure_%d", f.userID))
	concurrentlyCheckin(t, func() error { _, err := f.svc.ClaimPending(ctx, f.userID); return err })
	f.wallet(t, 3.5, 2)
	result, err := f.svc.ClaimPending(ctx, f.userID)
	require.NoError(t, err)
	require.Zero(t, result.Count)
}

func TestCheckinDatesAndConfig(t *testing.T) {
	f := checkinSetup(t)
	ctx := context.Background()
	for _, date := range []string{"", "2027-02-31", "9999-12-31"} {
		_, err := f.svc.SignIn(ctx, f.userID, date)
		require.ErrorIs(t, err, service.ErrCheckinInvalidDate)
	}
	_, err := f.svc.SignIn(ctx, f.userID, "2020-01-01")
	require.ErrorIs(t, err, service.ErrCheckinDate)
	cfg, err := f.svc.SaveTierConfig(ctx, f.tierID, service.CheckinConfig{})
	require.NoError(t, err)
	require.Equal(t, int64(100), cfg.MinCents)
	_, err = f.svc.SignIn(ctx, f.userID, f.date)
	require.ErrorIs(t, err, service.ErrCheckinClosed)
	cfg.Enabled = true
	_, err = f.svc.SaveTierConfig(ctx, f.tierID, cfg)
	require.NoError(t, err)
	f.exec(t, "UPDATE settings SET value='broken' WHERE key=$1", fmt.Sprintf("user_checkin_tier:%d", f.tierID))
	_, err = f.svc.SignIn(ctx, f.userID, f.date)
	require.ErrorIs(t, err, service.ErrCheckinUnavailable)
	_, err = f.svc.SaveTierConfig(ctx, f.tierID, cfg)
	require.NoError(t, err)
	f.exec(t, "UPDATE users SET balance=2 WHERE id=$1", f.userID)
	f.exec(t, fmt.Sprintf(`ALTER TABLE user_balance_credits ADD CONSTRAINT checkin_auto_%d CHECK (user_id<>%d OR source_type<>'checkin')`, f.userID, f.userID))
	_, err = f.svc.SignIn(ctx, f.userID, f.date)
	require.Error(t, err)
	f.wallet(t, 2, 0)
	status, err := f.svc.GetStatus(ctx, f.userID)
	require.NoError(t, err)
	require.Nil(t, status.Today)
	f.exec(t, fmt.Sprintf("ALTER TABLE user_balance_credits DROP CONSTRAINT checkin_auto_%d", f.userID))
	_, err = f.svc.SignIn(ctx, f.userID, f.date)
	require.NoError(t, err)
	f.wallet(t, 3, 1)
}

func (f checkinFixture) addUsage(t *testing.T) {
	t.Helper()
	f.exec(t, `WITH k AS (
		INSERT INTO api_keys(user_id,key,name) VALUES ($1,'checkin-'||$1::bigint,'test') RETURNING id
	), a AS (
		INSERT INTO accounts(name,platform,type) VALUES ('checkin','openai','apikey') RETURNING id
	) INSERT INTO usage_logs(user_id,api_key_id,account_id,model,billing_type,actual_cost,created_at)
	SELECT $1,k.id,a.id,'checkin-test',0,1,NOW() FROM k,a`, f.userID)
}

func (f checkinFixture) settleLoggedUsage(t *testing.T, day time.Time) {
	t.Helper()
	ctx := context.Background()
	end := day.AddDate(0, 0, 1)
	usage, err := f.credits.ListDailyBalanceUsage(ctx, day, end)
	require.NoError(t, err)
	for _, item := range usage {
		if item.UserID == f.userID {
			require.NoError(t, f.credits.SettleDailyUsage(ctx, item.UserID, item.Amount, day, end))
			return
		}
	}
	t.Fatal("missing wallet usage")
}

func TestCheckinDailySettlement(t *testing.T) {
	f := checkinSetup(t)
	ctx := context.Background()
	f.exec(t, "UPDATE users SET balance=1 WHERE id=$1", f.userID)
	f.exec(t, "UPDATE user_balance_credits SET amount=2,remaining_amount=2 WHERE user_id=$1", f.userID)
	f.addUsage(t)
	reward, err := f.svc.SignIn(ctx, f.userID, f.date)
	require.NoError(t, err)
	require.NotNil(t, reward.ClaimedAt)
	day, err := time.ParseInLocation(time.DateOnly, f.date, time.FixedZone("CST", 8*3600))
	require.NoError(t, err)
	f.settleLoggedUsage(t, day)
	view, err := f.tiers.GetUserTierView(ctx, f.userID)
	require.NoError(t, err)
	require.Zero(t, view.ConsumedAmount)
	var amount float64
	require.NoError(t, f.db.QueryRow("SELECT remaining_amount FROM user_balance_credits WHERE user_id=$1 AND source_type='checkin'", f.userID).Scan(&amount))
	require.Zero(t, amount)
}

func TestCheckinPrecisionAndInvalidProgress(t *testing.T) {
	f := checkinSetup(t)
	ctx := context.Background()
	f.exec(t, "UPDATE users SET balance=3 WHERE id=$1", f.userID)
	f.exec(t, "UPDATE user_balance_credits SET amount=1,remaining_amount=1,settled_until_date=CURRENT_DATE+1 WHERE user_id=$1", f.userID)
	f.exec(t, "INSERT INTO user_balance_credits(user_id,source_type,amount,remaining_amount) VALUES ($1,'admin',3,3)", f.userID)
	f.addUsage(t)
	f.exec(t, "UPDATE usage_logs SET actual_cost=0.9999999999 WHERE user_id=$1", f.userID)
	_, err := f.svc.SignIn(ctx, f.userID, f.date)
	require.ErrorIs(t, err, service.ErrCheckinUnavailable)
	f.wallet(t, 3, 0)
	f.exec(t, "UPDATE user_balance_credits SET settled_until_date=NULL WHERE user_id=$1", f.userID)
	reward, err := f.svc.SignIn(ctx, f.userID, f.date)
	require.NoError(t, err)
	require.Nil(t, reward.ClaimedAt)
	day, err := time.ParseInLocation(time.DateOnly, f.date, time.FixedZone("CST", 8*3600))
	require.NoError(t, err)
	f.settleLoggedUsage(t, day)
	var amount float64
	require.NoError(t, f.db.QueryRow("SELECT remaining_amount FROM user_balance_credits WHERE user_id=$1 AND source_type='redeem'", f.userID).Scan(&amount))
	require.Zero(t, amount)
}

func TestCheckinEligibility(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare string
		claimed bool
	}{
		{"spent today", "", false},
		{"expired", "UPDATE user_balance_credits SET expires_at=now()-interval '1 hour' WHERE user_id=$1 AND source_type='redeem'", false},
		{"earlier bonus", "UPDATE user_balance_credits SET expires_at=now()+interval '1 hour' WHERE user_id=$1 AND source_type='admin'", true},
		{"unsettled yesterday", "UPDATE usage_logs SET created_at=now()-interval '1 day' WHERE user_id=$1", false},
		{"subscription", "UPDATE usage_logs SET billing_type=1 WHERE user_id=$1", true},
		{"not yet logged", "DELETE FROM usage_logs WHERE user_id=$1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := checkinSetup(t)
			f.exec(t, "UPDATE users SET balance=2 WHERE id=$1", f.userID)
			f.exec(t, `UPDATE user_balance_credits SET amount=1, remaining_amount=1, created_at=now()-interval '2 days',
				expires_at=now()+interval '2 days' WHERE user_id=$1`, f.userID)
			f.exec(t, `INSERT INTO user_balance_credits(user_id,source_type,amount,remaining_amount)
				VALUES ($1,'admin',2,2)`, f.userID)
			f.addUsage(t)
			if tc.prepare != "" {
				f.exec(t, tc.prepare, f.userID)
			}
			reward, err := f.svc.SignIn(context.Background(), f.userID, f.date)
			require.NoError(t, err)
			require.Equal(t, tc.claimed, reward.ClaimedAt != nil)
		})
	}
}

func TestCheckinTierSelectionAndCap(t *testing.T) {
	f := checkinSetup(t)
	ctx := context.Background()
	high := tierList(t, f.tiers)[1].ID
	cfg := service.CheckinConfig{Enabled: true, MinCents: 10, MaxCents: 10, MonthlyCapCents: 310, ValidityDays: 2}
	_, err := f.svc.SaveTierConfig(ctx, high, cfg)
	require.NoError(t, err)
	require.NoError(t, f.tiers.ReorderTiers(ctx, []int64{high, f.tierID}))
	f.exec(t, `INSERT INTO user_checkin_rewards (user_id,tier_id,checkin_date,amount_cents,signed_at,expires_at)
		VALUES ($1,$2,'2020-01-01',300,'2020-01-01 07:00:00+08','2020-01-02 07:00:00+08')`, f.userID, f.tierID)
	old, err := f.svc.SignIn(ctx, f.userID, "2020-01-01")
	require.NoError(t, err)
	require.Equal(t, int64(300), old.AmountCents)
	status, err := f.svc.GetStatus(ctx, f.userID)
	require.NoError(t, err)
	require.Zero(t, status.MonthlyCents)
	require.Nil(t, status.Today)
	require.Empty(t, status.Pending)
	f.exec(t, `INSERT INTO settings(key,value,updated_at) VALUES ('user_tier_enabled','false',now())`)
	t.Cleanup(func() { f.db.Exec("DELETE FROM settings WHERE key='user_tier_enabled'") })
	_, err = f.svc.SignIn(ctx, f.userID, f.date)
	require.ErrorIs(t, err, service.ErrCheckinClosed)
	f.exec(t, `UPDATE settings SET value='invalid' WHERE key='user_tier_enabled'`)
	_, err = f.svc.SignIn(ctx, f.userID, f.date)
	require.ErrorIs(t, err, service.ErrCheckinUnavailable)
	f.exec(t, `DELETE FROM settings WHERE key='user_tier_enabled'`)
	reward, err := f.svc.SignIn(ctx, f.userID, f.date)
	require.NoError(t, err)
	require.Equal(t, int64(10), reward.AmountCents)
	require.Nil(t, reward.ClaimedAt)
	require.NoError(t, f.tiers.DeleteTier(ctx, high))
	f.exec(t, "UPDATE users SET balance=10 WHERE id=$1", f.userID)
	receipt, err := f.svc.ClaimPending(ctx, f.userID)
	require.NoError(t, err)
	require.Equal(t, int64(10), receipt.AmountCents)
}

type checkinClock struct {
	service.CheckinRepository
	now           time.Time
	crossMidnight bool
}

func (r *checkinClock) UserState(ctx context.Context, userID int64, lock bool) (service.CheckinUserState, error) {
	state, err := r.CheckinRepository.UserState(ctx, userID, lock)
	state.Now = r.now
	state.StartedAt = r.now
	if r.crossMidnight {
		state.StartedAt = r.now.Add(-time.Minute)
		r.crossMidnight = false
	}
	return state, err
}

func TestCheckinMonthAndMidnight(t *testing.T) {
	f := checkinSetup(t)
	ctx := context.Background()
	clock := &checkinClock{CheckinRepository: repository.NewCheckinRepository(f.client), now: time.Date(2026, 12, 30, 23, 59, 30, 0, time.FixedZone("CST", 8*3600))}
	svc := service.NewCheckinService(f.client, clock, f.tiers, repository.NewUserRepository(f.client, f.db))
	first, err := svc.SignIn(ctx, f.userID, "2026-12-30")
	require.NoError(t, err)
	clock.now = clock.now.Add(time.Minute)
	clock.crossMidnight = true
	same, err := svc.SignIn(ctx, f.userID, "2026-12-30")
	require.NoError(t, err)
	require.Equal(t, first.ID, same.ID)
	cfg := service.CheckinConfig{Enabled: true, MinCents: 1, MaxCents: 1, MonthlyCapCents: 31, ValidityDays: 1}
	_, err = svc.SaveTierConfig(ctx, f.tierID, cfg)
	require.NoError(t, err)
	_, err = svc.SignIn(ctx, f.userID, "2026-12-31")
	require.ErrorIs(t, err, service.ErrCheckinLimit)
	clock.now = clock.now.Add(24 * time.Hour)
	_, err = svc.SignIn(ctx, f.userID, "2026-12-31")
	require.ErrorIs(t, err, service.ErrCheckinDate)
	jan, err := svc.SignIn(ctx, f.userID, "2027-01-01")
	require.NoError(t, err)
	require.Equal(t, int64(1), jan.AmountCents)
	clock.now = jan.ExpiresAt
	status, err := svc.GetStatus(ctx, f.userID)
	require.NoError(t, err)
	require.Len(t, status.Pending, 1)
	require.Equal(t, first.ID, status.Pending[0].ID)
	require.Equal(t, int64(1), status.MonthlyCents)
}

func TestCheckinSettledUsageAndRedeemFirst(t *testing.T) {
	f := checkinSetup(t)
	ctx := context.Background()
	f.exec(t, "UPDATE users SET balance=1 WHERE id=$1", f.userID)
	f.exec(t, `UPDATE user_balance_credits SET amount=2,remaining_amount=2,created_at=now()-interval '2 days',expires_at=now()+interval '1 day' WHERE user_id=$1`, f.userID)
	f.addUsage(t)
	f.exec(t, "UPDATE usage_logs SET created_at=now()-interval '1 day' WHERE user_id=$1", f.userID)
	day, err := time.ParseInLocation(time.DateOnly, f.date, time.FixedZone("CST", 8*3600))
	require.NoError(t, err)
	require.NoError(t, f.credits.SettleDailyUsage(ctx, f.userID, 1, day.AddDate(0, 0, -1), day))
	reward, err := f.svc.SignIn(ctx, f.userID, f.date)
	require.NoError(t, err)
	require.NotNil(t, reward.ClaimedAt)
	require.NoError(t, f.credits.SettleDailyUsage(ctx, f.userID, 1, day, day.AddDate(0, 0, 1)))
	view, err := f.tiers.GetUserTierView(ctx, f.userID)
	require.NoError(t, err)
	require.Equal(t, float64(2), view.ConsumedAmount)
	expired, err := f.credits.ExpireDueCredits(ctx, reward.ExpiresAt, day, 500)
	require.NoError(t, err)
	for _, credit := range expired {
		if credit.UserID == f.userID {
			require.Equal(t, 1.0, credit.Amount)
			return
		}
	}
	t.Fatal("missing expired checkin credit")
}

func TestCheckinFallbackAndTierChange(t *testing.T) {
	f := checkinSetup(t)
	ctx := context.Background()
	f.exec(t, "UPDATE user_tiers SET enabled=false")
	_, err := f.svc.SignIn(ctx, f.userID, f.date)
	require.ErrorIs(t, err, service.ErrCheckinClosed)
	f.exec(t, "UPDATE user_tiers SET enabled=true,sort_order=1")
	f.exec(t, "UPDATE user_tiers SET code='first_recharge',trigger_type='first_recharge',threshold_usd=NULL WHERE id=$1", f.tierID)
	status, err := f.svc.GetStatus(ctx, f.userID)
	require.NoError(t, err)
	require.Empty(t, status.BlockedReason)
	high := tierList(t, f.tiers)[1]
	_, err = f.tiers.ClaimTier(ctx, f.userID, high.ID)
	require.NoError(t, err)
	_, err = f.svc.SignIn(ctx, f.userID, f.date)
	require.ErrorIs(t, err, service.ErrCheckinClosed)
	cfg := service.CheckinConfig{Enabled: true, MinCents: 35, MaxCents: 35, MonthlyCapCents: 1200, ValidityDays: 1}
	_, err = f.svc.SaveTierConfig(ctx, high.ID, cfg)
	require.NoError(t, err)
	reward, err := f.svc.SignIn(ctx, f.userID, f.date)
	require.NoError(t, err)
	require.Equal(t, int64(35), reward.AmountCents)
}

func TestCheckinInterruptedLockAndClaimRace(t *testing.T) {
	f := checkinSetup(t)
	ctx := context.Background()
	tx, err := f.db.Begin()
	require.NoError(t, err)
	defer tx.Rollback()
	_, err = tx.Exec("SELECT id FROM users WHERE id=$1 FOR UPDATE", f.userID)
	require.NoError(t, err)
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	_, err = f.svc.SignIn(short, f.userID, f.date)
	require.ErrorIs(t, err, service.ErrCheckinUnavailable)
	require.NoError(t, tx.Rollback())
	f.exec(t, "UPDATE users SET balance=2 WHERE id=$1", f.userID)
	f.exec(t, `INSERT INTO user_checkin_rewards(user_id,tier_id,checkin_date,amount_cents,signed_at,expires_at)
		VALUES ($1,$2,$3::date-1,50,NOW()-interval '24 hours',NOW()+interval '1 day')`, f.userID, f.tierID, f.date)
	errs := make(chan error, 2)
	go func() { _, err := f.svc.SignIn(ctx, f.userID, f.date); errs <- err }()
	go func() { _, err := f.svc.ClaimPending(ctx, f.userID); errs <- err }()
	require.NoError(t, <-errs)
	require.NoError(t, <-errs)
	f.wallet(t, 3.5, 2)
}

func TestCheckinMasterSwitch(t *testing.T) {
	f := checkinSetup(t)
	ctx := context.Background()
	f.exec(t, "DELETE FROM settings WHERE key='user_checkin_enabled'")
	status, err := f.svc.GetStatus(ctx, f.userID)
	require.NoError(t, err)
	require.Equal(t, "CHECKIN_CLOSED", status.BlockedReason)
	_, err = f.svc.SignIn(ctx, f.userID, f.date)
	require.ErrorIs(t, err, service.ErrCheckinClosed)
	f.exec(t, "INSERT INTO settings(key,value,updated_at) VALUES ('user_checkin_enabled','invalid',now())")
	_, err = f.svc.SignIn(ctx, f.userID, f.date)
	require.ErrorIs(t, err, service.ErrCheckinUnavailable)
	f.exec(t, "UPDATE settings SET value='true' WHERE key='user_checkin_enabled'")
	first, err := f.svc.SignIn(ctx, f.userID, f.date)
	require.NoError(t, err)
	f.exec(t, "UPDATE settings SET value='false' WHERE key='user_checkin_enabled'")
	again, err := f.svc.SignIn(ctx, f.userID, f.date)
	require.NoError(t, err)
	require.Equal(t, first.ID, again.ID)
	status, err = f.svc.GetStatus(ctx, f.userID)
	require.NoError(t, err)
	require.Equal(t, "CHECKIN_CLOSED", status.BlockedReason)
	require.Equal(t, first.ID, status.Today.ID)
	require.Len(t, status.Pending, 1)
	f.exec(t, "UPDATE users SET balance=2 WHERE id=$1", f.userID)
	concurrentlyCheckin(t, func() error { _, err := f.svc.ClaimPending(ctx, f.userID); return err })
	f.wallet(t, 3, 1)
}

func TestCheckinHTTP(t *testing.T) {
	f := checkinSetup(t)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	settings := service.NewSettingService(repository.NewSettingRepository(f.client), &config.Config{})
	var updates int
	settings.SetOnUpdateCallback(func() { updates++ })
	router.GET("/api/v1/settings/public", handler.NewSettingHandler(settings, "test").GetPublicSettings)
	h := &handler.Handlers{Checkin: handler.NewCheckinHandler(f.svc), Admin: &handler.AdminHandlers{Checkin: admin.NewCheckinHandler(f.svc, settings)}}
	auth := func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: f.userID})
		c.Set(string(middleware.ContextKeyUserRole), "admin")
		c.Next()
	}
	pass := func(c *gin.Context) { c.Next() }
	group := router.Group("/api/v1")
	routes.RegisterUserRoutes(group, h, middleware.JWTAuthMiddleware(auth), nil, middleware.AuditLogMiddleware(pass), nil, nil)
	routes.RegisterAdminRoutes(group, h, middleware.AdminAuthMiddleware(auth), middleware.AuditLogMiddleware(pass), middleware.StepUpAuthMiddleware(pass), nil, nil)
	request := func(method, path, body string, want int) string {
		t.Helper()
		res := httptest.NewRecorder()
		router.ServeHTTP(res, httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body)))
		require.Equal(t, want, res.Code, res.Body.String())
		return res.Body.String()
	}
	request("GET", "/admin/tiers/999999/checkin", "", 404)
	const switchPath = "/admin/tiers/checkin-switch"
	checkPublic := func(want bool) {
		t.Helper()
		field := fmt.Sprintf(`"user_checkin_enabled":%t`, want)
		require.Contains(t, request("GET", "/settings/public", "", 200), field)
		payload, err := settings.GetPublicSettingsForInjection(context.Background())
		require.NoError(t, err)
		injected, err := json.Marshal(payload)
		require.NoError(t, err)
		require.Contains(t, string(injected), field)
	}
	f.exec(t, "DELETE FROM settings WHERE key='user_checkin_enabled'")
	checkPublic(false)
	require.Contains(t, request("GET", switchPath, "", 200), `"enabled":false`)
	f.exec(t, "INSERT INTO settings(key,value,updated_at) VALUES ('user_checkin_enabled','invalid',now())")
	request("GET", switchPath, "", 503)
	checkPublic(false)
	request("PUT", switchPath, `{"enabled":false}`, 200)
	require.Contains(t, request("POST", "/user/checkin", fmt.Sprintf(`{"checkin_date":"%s"}`, f.date), 409), "CHECKIN_CLOSED")
	request("PUT", switchPath, `{"enabled":true}`, 200)
	require.Equal(t, 2, updates)
	require.Contains(t, request("GET", switchPath, "", 200), `"enabled":true`)
	checkPublic(true)
	cfg := fmt.Sprintf("/admin/tiers/%d/checkin", f.tierID)
	body := request("PUT", cfg, `{"enabled":true,"min_cents":33,"max_cents":33,"monthly_cap_cents":1030,"validity_days":3}`, 200)
	require.Contains(t, body, "monthly_cap_cents")
	request("PUT", cfg, `{"enabled":true,"min_cents":33,"max_cents":33,"monthly_cap_cents":1000,"validity_days":3}`, 400)
	result := request("POST", "/user/checkin", fmt.Sprintf(`{"checkin_date":"%s","user_id":99999}`, f.date), 200)
	require.Contains(t, result, `"amount_cents":33`)
	status := request("GET", "/user/checkin", "", 200)
	require.Contains(t, status, `"monthly_cents":33`)
	require.NotContains(t, status, "monthly_cap")
	require.NotContains(t, status, "min_cents")
	request("POST", "/user/checkin/claim", "", 409)
	f.exec(t, "UPDATE users SET balance=5 WHERE id=$1", f.userID)
	f.exec(t, "UPDATE settings SET value='broken' WHERE key=$1", fmt.Sprintf("user_checkin_tier:%d", f.tierID))
	claim := request("POST", "/user/checkin/claim", "", 200)
	require.Contains(t, claim, `"count":1`)
	f.wallet(t, 5.33, 1)
}

func TestCheckinConcurrentConfigAndUpgrade(t *testing.T) {
	f := checkinSetup(t)
	ctx := context.Background()
	clock := &checkinClock{CheckinRepository: repository.NewCheckinRepository(f.client), now: time.Date(2027, 1, 2, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))}
	svc := service.NewCheckinService(f.client, clock, f.tiers, repository.NewUserRepository(f.client, f.db))
	first, err := svc.SignIn(ctx, f.userID, "2027-01-02")
	require.NoError(t, err)
	high := tierList(t, f.tiers)[1].ID
	cfg := service.CheckinConfig{Enabled: true, MinCents: 2, MaxCents: 2, MonthlyCapCents: 62, ValidityDays: 3}
	concurrentlyCheckin(t, func() error { _, err := svc.SaveTierConfig(ctx, high, cfg); return err })
	_, err = f.tiers.ClaimTier(ctx, f.userID, high)
	require.NoError(t, err)
	clock.now = clock.now.Add(24 * time.Hour)
	_, err = svc.SignIn(ctx, f.userID, "2027-01-03")
	require.ErrorIs(t, err, service.ErrCheckinLimit)
	status, err := svc.GetStatus(ctx, f.userID)
	require.NoError(t, err)
	require.Equal(t, first.AmountCents, status.MonthlyCents)
}
