package service

import (
	"context"
	"errors"
	"strconv"
	"time"
)

// 管理端和签到事务使用相同的开关语义，缺少配置时默认关闭。
func parseCheckinSwitch(value string, err error) (bool, error) {
	if errors.Is(err, ErrSettingNotFound) {
		return false, nil
	}
	if err != nil {
		return false, ErrCheckinUnavailable.WithCause(err)
	}
	switch value {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, ErrCheckinUnavailable
	}
}

func (s *SettingService) IsUserCheckinEnabled(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return parseCheckinSwitch(s.settingRepo.GetValue(ctx, SettingKeyUserCheckinEnabled))
}

func (s *SettingService) SetUserCheckinEnabled(ctx context.Context, enabled bool) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := s.settingRepo.Set(ctx, SettingKeyUserCheckinEnabled, strconv.FormatBool(enabled)); err != nil {
		return ErrCheckinUnavailable.WithCause(err)
	}
	if s.onUpdate != nil {
		s.onUpdate()
	}
	return nil
}
