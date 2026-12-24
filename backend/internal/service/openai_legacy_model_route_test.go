//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLegacyOpenAIModelRoute(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)
	const route = "3:gpt-6.3-astra:200:220"
	const model = "gpt-6.3-astra"
	const session = "shared-session"
	ctx := context.Background()
	group := int64(3)
	setup := func(batch bool, cache schedulerTestConcurrencyCache) *OpenAIGatewayService {
		accounts := newLegacySchedulerDecisionTestAccounts(group, true)
		accounts[0].ID, accounts[0].Priority = 200, 9
		accounts[1].ID, accounts[1].Priority = 220, 1
		svc := newLegacySchedulerDecisionTestService(accounts, batch, cache)
		svc.cfg.Gateway.Scheduling.OpenAIModelRoute = route
		require.NoError(t, svc.BindStickySession(ctx, &group, session, 220))
		return svc
	}
	for _, tc := range []struct {
		name  string
		batch bool
		cache schedulerTestConcurrencyCache
	}{
		{"batch", true, schedulerTestConcurrencyCache{loadMap: map[int64]*AccountLoadInfo{200: {AccountID: 200, LoadRate: 75}}}},
		{"load_unavailable", true, schedulerTestConcurrencyCache{loadBatchErr: errors.New("load unavailable")}},
		{"priority_lru", false, schedulerTestConcurrencyCache{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := setup(tc.batch, tc.cache)
			choose := func(m, previous string, excluded map[int64]struct{}, want int64, routed bool) {
				sel, decision, err := svc.SelectAccountWithSchedulerForCapability(ctx, &group, previous, session, m, excluded,
					OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityChatCompletions, false, false, true)
				require.NoError(t, err)
				require.NotNil(t, sel)
				defer releaseLegacySchedulerDecisionSelection(sel)
				require.Equal(t, want, sel.Account.ID)
				require.Equal(t, previous != "", decision.StickyPreviousHit)
				if routed {
					require.Empty(t, sel.SessionHashForBinding(session))
				} else {
					require.Equal(t, session, sel.SessionHashForBinding(session))
				}
				require.NoError(t, svc.BindStickySessionAfterProfitAdmission(ctx, &group, sel.SessionHashForBinding(session), sel.Account.ID))
				id, err := svc.getStickySessionAccountID(ctx, &group, session)
				require.NoError(t, err)
				require.Equal(t, int64(220), id)
			}
			choose(model, "", nil, 200, true)
			choose(model, "", map[int64]struct{}{200: {}}, 220, true)
			choose(model, "", nil, 200, true)
			choose("gpt-6.2-sol", "", nil, 220, false)
			choose("gpt-6.2-astra", "", nil, 220, false)
			require.NoError(t, svc.getOpenAIWSStateStore().BindResponseAccount(ctx, group, "resp_existing", 220, time.Hour))
			choose(model, "resp_existing", nil, 220, true)
			_, _, err := svc.SelectAccountWithScheduler(ctx, &group, "", session, model, map[int64]struct{}{200: {}, 220: {}}, OpenAIUpstreamTransportAny, false)
			require.ErrorIs(t, err, ErrNoAvailableAccounts)
			for _, rule := range []string{"", "10:gpt-6.3-astra:200:220", "3:gpt-6.3-astra:200:200", "3:gpt-6.3-astra:200:x"} {
				svc.cfg.Gateway.Scheduling.OpenAIModelRoute = rule
				choose(model, "", nil, 220, false)
			}
		})
	}
	t.Run("capacity_and_recovery", func(t *testing.T) {
		load := &AccountLoadInfo{AccountID: 200, LoadRate: 100}
		slots := map[int64]bool{200: false}
		svc := setup(true, schedulerTestConcurrencyCache{loadMap: map[int64]*AccountLoadInfo{200: load}, acquireResults: slots})
		choose := func(want int64, acquired bool) {
			sel, _, err := svc.SelectAccountWithScheduler(ctx, &group, "", "", model, nil, OpenAIUpstreamTransportAny, false)
			require.NoError(t, err)
			defer releaseLegacySchedulerDecisionSelection(sel)
			require.Equal(t, want, sel.Account.ID)
			require.Equal(t, acquired, sel.Acquired)
		}
		choose(220, true)
		load.LoadRate = 0
		// The batch cache snapshots the old load. Wait for the scheduler to
		// see the new load before exercising slot contention and recovery.
		time.Sleep(defaultAccountLoadBatchCacheTTL + 20*time.Millisecond)
		choose(220, true)
		slots[220] = false
		choose(200, false)
		slots[200], slots[220] = true, true
		choose(200, true)
	})
}
