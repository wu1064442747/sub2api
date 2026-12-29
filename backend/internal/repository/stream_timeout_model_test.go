//go:build unit

package repository

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type streamTimeoutSettingsRepo struct {
	service.SettingRepository
	value string
}

func (s *streamTimeoutSettingsRepo) GetValue(_ context.Context, key string) (string, error) {
	if key != service.SettingKeyStreamTimeoutSettings {
		return "", service.ErrSettingNotFound
	}
	return s.value, nil
}

type streamTimeoutAccounts struct {
	service.AccountRepository
	id                         int64
	scope, reason              string
	until                      time.Time
	modelWrites, accountWrites int
	failure                    error
}

func (r *streamTimeoutAccounts) SetModelRateLimit(_ context.Context, id int64, scope string, until time.Time, reason ...string) error {
	r.id, r.scope, r.until, r.reason = id, scope, until, reason[0]
	r.modelWrites++
	return r.failure
}

func (r *streamTimeoutAccounts) SetTempUnschedulable(_ context.Context, _ int64, until time.Time, _ string) error {
	r.accountWrites++
	r.until = until
	return nil
}

func newModelTimeoutCache(t *testing.T) (service.TimeoutCounterCache, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return NewTimeoutCounterCache(client), mr
}

func TestStreamTimeoutModelAtomicWindow(t *testing.T) {
	cache, mr := newModelTimeoutCache(t)
	record := func() (int64, error) { return cache.RecordModelTimeout(t.Context(), 7, "model-a", 10, 3, 15) }
	n, err := record()
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	mr.FastForward(9 * time.Minute)
	n, err = record()
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	mr.FastForward(time.Minute)
	n, err = record()
	require.NoError(t, err)
	require.EqualValues(t, 1, n, "the second event must not extend the fixed window")

	var trips atomic.Int32
	var wg sync.WaitGroup
	for range 24 {
		wg.Go(func() {
			value, err := record()
			if err != nil {
				t.Error(err)
			}
			if value >= 3 {
				trips.Add(1)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, trips.Load())
	mr.FastForward(14 * time.Second)
	n, err = record()
	require.NoError(t, err)
	require.Zero(t, n)
	mr.FastForward(time.Second)
	n, err = record()
	require.NoError(t, err)
	require.EqualValues(t, 1, n, "late failures must not prolong the pause")
}

func TestStreamTimeoutModelIsolation(t *testing.T) {
	for _, platform := range []string{service.PlatformOpenAI, service.PlatformAnthropic, service.PlatformGemini, service.PlatformGrok, service.PlatformDeepseek} {
		t.Run(platform, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Gateway.StreamTimeoutModelCooldownSeconds = 15
			accounts := &streamTimeoutAccounts{}
			settings := &streamTimeoutSettingsRepo{value: `{"enabled":true,"action":"temp_unsched","temp_unsched_minutes":5,"threshold_count":3,"threshold_window_minutes":10}`}
			svc := service.NewRateLimitService(accounts, nil, cfg, nil, nil)
			svc.SetSettingService(service.NewSettingService(settings, cfg))
			counter, _ := newModelTimeoutCache(t)
			svc.SetTimeoutCounterCache(counter)
			a := service.Account{ID: 7, Platform: platform, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
				Credentials: map[string]any{"model_mapping": map[string]any{"alias": "model-a", "model-a": "model-a", "model-b": "model-b"}}}
			b := a
			b.ID = 8
			ctx := t.Context()
			require.False(t, svc.HandleStreamTimeout(ctx, &a, "alias"))
			require.False(t, svc.HandleStreamTimeout(ctx, &a, "model-a"))
			require.False(t, svc.HandleStreamTimeout(ctx, &b, "model-a"))
			require.False(t, svc.HandleStreamTimeout(ctx, &a, "model-b"))
			require.False(t, svc.HandleStreamTimeout(ctx, &a, " "))
			require.Zero(t, accounts.modelWrites)
			now := time.Now()
			require.True(t, svc.HandleStreamTimeout(ctx, &a, "alias"))
			require.Equal(t, a.ID, accounts.id)
			require.Equal(t, "stream_timeout:model-a", accounts.scope)
			require.Equal(t, "stream_timeout", accounts.reason)
			require.False(t, accounts.until.Before(now.Add(15*time.Second)))
			require.False(t, accounts.until.After(time.Now().Add(15*time.Second)))
			require.False(t, svc.HandleStreamTimeout(ctx, &a, "model-a"))
			require.Equal(t, 1, accounts.modelWrites)
			require.Zero(t, accounts.accountWrites)
			limits := map[string]any{accounts.scope: map[string]any{"rate_limit_reset_at": accounts.until.Format(time.RFC3339Nano), "reason": accounts.reason}}
			a.Extra = map[string]any{"model_rate_limits": limits}
			snapshot := buildSchedulerMetadataAccount(a)
			require.False(t, snapshot.IsSchedulableForModel("alias"))
			require.False(t, snapshot.IsSchedulableForModel("model-a"))
			require.True(t, snapshot.IsSchedulableForModel("model-b"))
			require.True(t, b.IsSchedulableForModel("model-a"))
			require.True(t, snapshot.IsSchedulable())
			require.Positive(t, snapshot.GetModelRateLimitRemainingTime("model-a"))
			limits[accounts.scope] = map[string]any{"rate_limit_reset_at": now.Format(time.RFC3339Nano)}
			require.True(t, a.IsSchedulableForModel("alias"))
			limits["model-a"] = map[string]any{"rate_limit_reset_at": now.Add(time.Hour).Format(time.RFC3339Nano)}
			require.False(t, a.IsSchedulableForModel("alias"), "existing upstream limits must remain intact")
		})
	}
}

func TestStreamTimeoutModelPolicyBoundaries(t *testing.T) {
	cfg := &config.Config{}
	cfg.Gateway.StreamTimeoutModelCooldownSeconds = 15
	accounts := &streamTimeoutAccounts{failure: errors.New("write failed")}
	settings := &streamTimeoutSettingsRepo{value: `{"enabled":false,"action":"temp_unsched","threshold_count":1}`}
	svc := service.NewRateLimitService(accounts, nil, cfg, nil, nil)
	svc.SetSettingService(service.NewSettingService(settings, cfg))
	cache, _ := newModelTimeoutCache(t)
	a := &service.Account{ID: 4, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}
	timeout := func() bool { return svc.HandleStreamTimeout(t.Context(), a, "gpt-6.3-astra") }
	require.False(t, timeout())
	settings.value = `{"enabled":true,"action":"temp_unsched","threshold_count":1,"temp_unsched_minutes":5}`
	require.False(t, timeout(), "missing cache must not pause the account")
	svc.SetTimeoutCounterCache(cache)
	require.False(t, timeout(), "write failure must not pause the account")
	require.Equal(t, 1, accounts.modelWrites)
	require.Zero(t, accounts.accountWrites)
	cfg.Gateway.StreamTimeoutModelCooldownSeconds = 0
	require.True(t, timeout())
	require.Equal(t, 1, accounts.accountWrites)
	require.WithinDuration(t, time.Now().Add(5*time.Minute), accounts.until, time.Second)
}
