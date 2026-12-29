package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func (s *Service) statisticDates(ctx context.Context, account, start, end string) (domain.StatisticRange, error) {
	profile, err := s.Auth.Accounts.Profile(ctx, account)
	if err != nil {
		return domain.StatisticRange{}, err
	}
	zone := "UTC"
	if profile.Zone != nil && *profile.Zone != "" {
		zone = *profile.Zone
	}
	return domain.StatisticDates(zone, start, end)
}

func (s *Service) Statistics(ctx context.Context, sc domain.Scope, metric, start, end string) ([]domain.View, error) {
	mode, err := s.Apps.StatisticMode(ctx, sc)
	if err != nil {
		return nil, err
	}
	if err = domain.CheckStatisticMode(metric, mode); err != nil {
		return nil, err
	}
	dates, err := s.statisticDates(ctx, sc.Account, start, end)
	if err != nil {
		return nil, err
	}
	days, err := s.Apps.Statistics(ctx, sc, metric, dates)
	if err != nil {
		return nil, err
	}
	data := make([]domain.View, len(days))
	for i, day := range days {
		data[i] = day.View(metric)
	}
	return data, nil
}
