package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/setting"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type CheckinService struct {
	client *dbent.Client
	repo   CheckinRepository
	tiers  *UserTierService
	users  UserRepository
}

func NewCheckinService(client *dbent.Client, repo CheckinRepository, tiers *UserTierService, users UserRepository) *CheckinService {
	return &CheckinService{client: client, repo: repo, tiers: tiers, users: users}
}

func checkinKey(id int64) string { return "user_checkin_tier:" + strconv.FormatInt(id, 10) }

func checkinSetting(ctx context.Context, client *dbent.Client, key string) (string, error) {
	row, err := client.Setting.Query().Where(setting.KeyEQ(key)).Only(ctx)
	if dbent.IsNotFound(err) {
		return "", ErrSettingNotFound
	}
	if err != nil {
		return "", err
	}
	return row.Value, nil
}

func readCheckinConfig(ctx context.Context, client *dbent.Client, tierID int64) (CheckinConfig, error) {
	var config CheckinConfig
	value, err := checkinSetting(ctx, client, checkinKey(tierID))
	if errors.Is(err, ErrSettingNotFound) {
		return config, nil
	}
	if err != nil {
		return config, err
	}
	var enabled struct {
		Enabled *bool `json:"enabled"`
	}
	if json.Unmarshal([]byte(value), &enabled) != nil || enabled.Enabled == nil ||
		json.Unmarshal([]byte(value), &config) != nil || config.validate() != nil {
		return CheckinConfig{}, ErrCheckinUnavailable
	}
	return config, nil
}

func (s *CheckinService) GetTierConfig(ctx context.Context, tierID int64) (CheckinConfig, error) {
	if _, err := s.tiers.repo.GetTierByID(ctx, tierID); err != nil {
		return CheckinConfig{}, err
	}
	return readCheckinConfig(ctx, s.client, tierID)
}

func (s *CheckinService) SaveTierConfig(ctx context.Context, tierID int64, cfg CheckinConfig) (CheckinConfig, error) {
	if err := cfg.validate(); err != nil {
		return CheckinConfig{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := s.client.Tx(ctx)
	if err != nil {
		return CheckinConfig{}, err
	}
	defer tx.Rollback()
	client := tx.Client()
	rows, err := client.QueryContext(ctx, "SELECT id FROM user_tiers WHERE id=$1 FOR UPDATE", tierID)
	if err != nil {
		return CheckinConfig{}, err
	}
	exists := rows.Next()
	if err := rows.Close(); err != nil {
		return CheckinConfig{}, err
	}
	if err := rows.Err(); err != nil {
		return CheckinConfig{}, err
	}
	if !exists {
		return CheckinConfig{}, ErrUserTierNotFound
	}
	if cfg == (CheckinConfig{}) {
		cfg, err = readCheckinConfig(ctx, client, tierID)
		if err != nil {
			return CheckinConfig{}, err
		}
		cfg.Enabled = false
	}
	value, err := json.Marshal(cfg)
	if err != nil {
		return CheckinConfig{}, err
	}
	err = client.Setting.Create().SetKey(checkinKey(tierID)).SetValue(string(value)).SetUpdatedAt(time.Now()).OnConflictColumns(setting.FieldKey).UpdateNewValues().Exec(ctx)
	if err != nil {
		return CheckinConfig{}, err
	}
	return cfg, tx.Commit()
}

func requireCheckinEnabled(ctx context.Context) error {
	client := dbent.TxFromContext(ctx).Client()
	enabled, err := parseCheckinSwitch(checkinSetting(ctx, client, SettingKeyUserCheckinEnabled))
	if err != nil {
		return err
	}
	if !enabled {
		return ErrCheckinClosed
	}
	return nil
}

func (s *CheckinService) configForUser(ctx context.Context, userID int64) (int64, CheckinConfig, error) {
	client := dbent.TxFromContext(ctx).Client()
	raw, err := checkinSetting(ctx, client, SettingKeyUserTierEnabled)
	if err != nil && !errors.Is(err, ErrSettingNotFound) {
		return 0, CheckinConfig{}, err
	}
	if isFalseSettingValue(raw) {
		return 0, CheckinConfig{}, ErrCheckinClosed
	}
	if strings.TrimSpace(raw) != "" && !isTrueSettingValue(raw) {
		return 0, CheckinConfig{}, ErrCheckinUnavailable
	}
	view, err := s.tiers.userTierView(ctx, userID, true)
	if err != nil {
		return 0, CheckinConfig{}, err
	}
	if len(view.Tiers) == 0 {
		return 0, CheckinConfig{}, ErrCheckinClosed
	}
	id := view.Tiers[0].TierID
	if view.CurrentTier != nil {
		id = view.CurrentTier.TierID
	}
	cfg, err := readCheckinConfig(ctx, client, id)
	if err != nil {
		return 0, CheckinConfig{}, err
	}
	if !cfg.Enabled {
		return id, cfg, ErrCheckinClosed
	}
	return id, cfg, nil
}

func (s *CheckinService) GetStatus(ctx context.Context, userID int64) (*CheckinStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := s.client.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	ctx = dbent.NewTxContext(ctx, tx)
	state, err := s.repo.UserState(ctx, userID, false)
	if err != nil {
		return nil, err
	}
	now := state.Now.In(checkinZone)
	result := &CheckinStatus{Date: now.Format(time.DateOnly)}
	result.Today, err = s.repo.RewardOn(ctx, userID, result.Date)
	if err != nil {
		return nil, err
	}
	result.MonthlyCents, err = s.repo.MonthlyTotal(ctx, userID, now)
	if err != nil {
		return nil, err
	}
	result.Pending, err = s.repo.Pending(ctx, userID, now)
	if err != nil {
		return nil, err
	}
	var cfg CheckinConfig
	err = requireCheckinEnabled(ctx)
	if err == nil && result.Today == nil {
		_, cfg, err = s.configForUser(ctx, userID)
	}
	switch {
	case errors.Is(err, ErrCheckinClosed):
		result.BlockedReason = ErrCheckinClosed.Reason
	case err != nil:
		slog.Error("checkin configuration unavailable", "user_id", userID, "error_type", fmt.Sprintf("%T", err))
		result.BlockedReason = ErrCheckinUnavailable.Reason
	case result.Today == nil && cfg.upperBound(now, result.MonthlyCents) == 0:
		result.BlockedReason = ErrCheckinLimit.Reason
	}
	return result, nil
}

var errCheckinMidnight = errors.New("checkin transaction crossed midnight")

type checkinResult struct {
	reward    *CheckinReward
	claim     CheckinClaim
	tierID    int64
	duplicate bool
}

// 保留入账失败阶段和批次标识，事务重试仍按底层数据库错误判定。
type checkinCreditError struct {
	error
	stage    string
	rewardID int64
}

func (e *checkinCreditError) Unwrap() error { return e.error }

func (s *CheckinService) SignIn(ctx context.Context, userID int64, date string) (*CheckinReward, error) {
	if day, err := time.Parse(time.DateOnly, date); err != nil || day.Year() < 1 {
		return nil, ErrCheckinInvalidDate
	}
	result, err := s.run(ctx, userID, date)
	if err != nil {
		return nil, err
	}
	return result.reward, nil
}

func (s *CheckinService) ClaimPending(ctx context.Context, userID int64) (*CheckinClaim, error) {
	result, err := s.run(ctx, userID, "")
	if err != nil {
		return nil, err
	}
	return &result.claim, nil
}

func (s *CheckinService) run(ctx context.Context, userID int64, date string) (*checkinResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	result, err := s.transact(ctx, userID, date)
	var pg interface{ SQLState() string }
	if errors.Is(err, errCheckinMidnight) || (errors.As(err, &pg) && pg.SQLState() == "40001") {
		result, err = s.transact(ctx, userID, date)
	}
	if err != nil {
		log := slog.With("user_id", userID, "date", date, "error_type", fmt.Sprintf("%T", err))
		var creditErr *checkinCreditError
		if errors.As(err, &creditErr) {
			log = log.With("stage", creditErr.stage, "reward_id", creditErr.rewardID)
		}
		if infraerrors.Code(err) >= 500 {
			err = ErrCheckinUnavailable.WithCause(err)
		}
		log.Warn("checkin failed", "reason", infraerrors.Reason(err))
		return nil, err
	}
	if result.claim.Count > 0 {
		s.invalidate(ctx, userID)
	}
	var rewardID int64
	if result.reward != nil {
		rewardID = result.reward.ID
	}
	slog.Info("checkin completed", "user_id", userID, "date", date, "tier_id", result.tierID, "reward_id", rewardID, "duplicate", result.duplicate, "claimed", result.claim.Count)
	return result, nil
}

func (s *CheckinService) transact(ctx context.Context, userID int64, date string) (*checkinResult, error) {
	tx, err := s.client.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	ctx = dbent.NewTxContext(ctx, tx)
	state, err := s.repo.UserState(ctx, userID, true)
	if err != nil {
		return nil, err
	}
	now := state.Now.In(checkinZone).Truncate(time.Microsecond)
	today := now.Format(time.DateOnly)
	if date > today {
		return nil, ErrCheckinInvalidDate
	}
	if state.StartedAt.In(checkinZone).Format(time.DateOnly) != today {
		return nil, errCheckinMidnight
	}
	result := &checkinResult{claim: CheckinClaim{Pending: []CheckinReward{}}}
	var rewards []CheckinReward
	if date != "" {
		existing, err := s.repo.RewardOn(ctx, userID, date)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			return &checkinResult{reward: existing, duplicate: true}, nil
		}
		if date != today {
			return nil, ErrCheckinDate
		}
		if err := requireCheckinEnabled(ctx); err != nil {
			return nil, err
		}
		id, cfg, err := s.configForUser(ctx, userID)
		if err != nil {
			return nil, err
		}
		total, err := s.repo.MonthlyTotal(ctx, userID, now)
		if err != nil {
			return nil, err
		}
		reward, err := cfg.draw(now, total)
		if err != nil {
			return nil, err
		}
		if err := s.repo.InsertReward(ctx, userID, id, now, &reward); err != nil {
			return nil, err
		}
		result.reward = &reward
		result.tierID = id
		rewards = []CheckinReward{reward}
	} else {
		rewards, err = s.repo.Pending(ctx, userID, now)
		if err != nil {
			return nil, err
		}
		if len(rewards) == 0 {
			return result, nil
		}
	}
	eligible := false
	if state.BalancePositive {
		start := time.Now()
		eligible, err = s.repo.HasRedeem(ctx, userID, now)
		slog.Info("checkin eligibility", "user_id", userID, "elapsed_ms", time.Since(start).Milliseconds(), "eligible", eligible, "failed", err != nil)
		if err != nil {
			return nil, err
		}
	}
	if eligible {
		result.claim.AmountCents, err = s.credit(ctx, userID, now, rewards)
		if err != nil {
			return nil, err
		}
		result.claim.Count = len(rewards)
		if result.reward != nil {
			result.reward.ClaimedAt = &now
		}
	} else if date == "" {
		return nil, ErrCheckinRedeem
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *CheckinService) credit(ctx context.Context, userID int64, now time.Time, rewards []CheckinReward) (int64, error) {
	ids := make([]int64, 0, len(rewards))
	var total int64
	for _, r := range rewards {
		ids = append(ids, r.ID)
		total += r.AmountCents
	}
	if err := s.repo.MarkClaimed(ctx, userID, now, ids); err != nil {
		return 0, &checkinCreditError{error: err, stage: "mark_claimed"}
	}
	if _, err := s.users.AdjustBalance(ctx, userID, float64(total)/100); err != nil {
		return 0, &checkinCreditError{error: err, stage: "adjust_balance"}
	}
	for _, r := range rewards {
		err := s.tiers.balanceCreditRepo.CreateCredit(ctx, BalanceCreditCreate{
			UserID: userID, SourceType: BalanceCreditSourceCheckin, SourceID: strconv.FormatInt(r.ID, 10),
			Amount: float64(r.AmountCents) / 100, ExpiresAt: &r.ExpiresAt,
		})
		if err != nil {
			return 0, &checkinCreditError{error: err, stage: "create_credit", rewardID: r.ID}
		}
	}
	return total, nil
}

func (s *CheckinService) invalidate(ctx context.Context, userID int64) {
	ctx = context.WithoutCancel(ctx)
	if s.tiers.authCacheInvalidator != nil {
		authCtx, cancel := context.WithTimeout(ctx, time.Second)
		s.tiers.authCacheInvalidator.InvalidateAuthCacheByUserID(authCtx, userID)
		cancel()
	}
	if s.tiers.billingCacheService != nil {
		for attempt := 1; attempt <= 2; attempt++ {
			balanceCtx, cancel := context.WithTimeout(ctx, time.Second)
			err := s.tiers.billingCacheService.InvalidateUserBalance(balanceCtx, userID)
			cancel()
			if err == nil {
				return
			}
			slog.Warn("checkin balance cache invalidation failed", "user_id", userID, "attempt", attempt)
		}
	}
}
