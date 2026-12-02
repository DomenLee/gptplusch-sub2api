//go:build unit

package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

func TestForcePrioritySchedulingEntry(t *testing.T) {
	const f, n, other int64 = 38101, 38102, 38103
	groupID := int64(38100)
	model := "gpt-5.1"
	for _, mode := range []struct {
		name, advanced, weighted string
		batch                    bool
	}{
		{"legacy batch", "false", "false", true},
		{"legacy nonbatch", "false", "false", false},
		{"advanced", "true", "false", true},
		{"advanced weighted", "true", "true", true},
	} {
		for _, tc := range []struct {
			name                   string
			routed, busy, excluded []int64
			sticky, want, bound    int64
			wait, hit              bool
		}{
			{name: "preempt sticky", sticky: n, want: f},
			{name: "full force preserves available sticky", sticky: n, busy: []int64{f}, want: n, hit: true},
			{name: "busy force and sticky spill past top k", sticky: n, busy: []int64{f, n}, want: other, bound: n},
			{name: "only wait when entire group is full", sticky: n, busy: []int64{f, n, other}, want: f, bound: n, wait: true},
			{name: "routed normal before outside sticky force", routed: []int64{n}, sticky: f, want: n},
			{name: "routed force before routed sticky", routed: []int64{f, n}, sticky: n, want: f},
			{name: "full routed force spills inside route first", routed: []int64{f, n}, sticky: other, busy: []int64{f}, want: n},
			{name: "route exhausted use outside account", routed: []int64{f, n}, busy: []int64{f, n}, want: other},
			{name: "route full and outside force full still find normal", routed: []int64{n}, busy: []int64{n, f}, want: other},
			{name: "excluded route spills", routed: []int64{n}, excluded: []int64{n}, want: f},
			{name: "all busy outside force gets wait", routed: []int64{n}, busy: []int64{f, n, other}, want: f, wait: true},
		} {
			t.Run(mode.name+"/"+tc.name, func(t *testing.T) {
				accounts := newLegacySchedulerDecisionTestAccounts(groupID, true)
				accounts[0].ForcePriority = true
				third := accounts[1]
				third.ID = other
				third.Priority = 90
				accounts = append(accounts, third)
				var tried []int64
				slots := schedulerTestConcurrencyCache{acquireResults: map[int64]bool{}, acquiredIDs: &tried}
				for _, id := range tc.busy {
					slots.acquireResults[id] = false
				}
				svc := newLegacySchedulerDecisionTestService(accounts, mode.batch, slots)
				svc.cfg.Gateway.OpenAIWS.LBTopK = 1
				svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService(mode.advanced, mode.weighted)
				ctx := context.WithValue(context.Background(), ctxkey.Group, &Group{ID: groupID, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true, ModelRoutingEnabled: true, ModelRouting: map[string][]int64{model: tc.routed}})
				const session = "force-entry"
				if tc.sticky != 0 {
					require.NoError(t, svc.setStickySessionAccountID(ctx, &groupID, session, tc.sticky, time.Hour))
				}
				excluded := map[int64]struct{}{}
				for _, id := range tc.excluded {
					excluded[id] = struct{}{}
				}
				got, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", session, model, excluded, OpenAIUpstreamTransportAny, false)
				require.NoError(t, err)
				require.NotNil(t, got)
				defer releaseLegacySchedulerDecisionSelection(got)
				require.Equal(t, tc.want, got.Account.ID, "slot probes %v", tried)
				require.Equal(t, !tc.wait, got.Acquired)
				require.Equal(t, tc.hit, decision.StickySessionHit)
				if tc.wait {
					require.NotNil(t, got.WaitPlan)
					require.Equal(t, tc.want, got.WaitPlan.AccountID)
				} else {
					require.Nil(t, got.WaitPlan)
				}
				wantBound := tc.bound
				if !tc.wait && wantBound == 0 {
					wantBound = tc.want
				}
				bound, err := svc.getStickySessionAccountID(ctx, &groupID, session)
				if wantBound == 0 {
					require.ErrorIs(t, err, ErrStickySessionNotFound)
				} else {
					require.NoError(t, err)
					require.Equal(t, wantBound, bound)
				}
				for _, id := range tc.excluded {
					require.NotContains(t, tried, id)
				}
			})
		}
	}
}

// The selected account serves this request. The bound account owns the next one.
func TestForcePriorityBindingAfterAdmission(t *testing.T) {
	const f, n int64 = 38101, 38102
	groupID := int64(38100)
	for _, mode := range []struct {
		name, advanced, weighted string
		batch                    bool
	}{
		{"legacy batch", "false", "false", true}, {"legacy sequential", "false", "false", false}, {"advanced", "true", "false", true}, {"weighted", "true", "true", true},
	} {
		for _, tc := range []struct {
			name                                      string
			sticky, selected, bound                   int64
			routed, profit, highLoad, forceBusy, wait bool
		}{
			{name: "route spill", sticky: f, selected: n, bound: f, routed: true, forceBusy: true},
			{name: "profit admission", sticky: n, selected: f, bound: f, profit: true},
			{name: "weighted load is not capacity", sticky: n, selected: f, bound: f, highLoad: true},
			{name: "outside route has real capacity", sticky: f, selected: n, bound: f, routed: true, forceBusy: true, highLoad: true},
			{name: "same pool temporary spill", sticky: f, selected: n, bound: f, forceBusy: true},
			{name: "profit admission after waiting", sticky: n, selected: f, bound: f, profit: true, wait: true},
		} {
			t.Run(mode.name+"/"+tc.name, func(t *testing.T) {
				accounts := newLegacySchedulerDecisionTestAccounts(groupID, true)
				accounts[0].ForcePriority = true
				factor := 1
				accounts[0].LoadFactor = &factor
				accounts[0].Concurrency = 10
				var tried []int64
				slots := schedulerTestConcurrencyCache{acquiredIDs: &tried, acquireResults: map[int64]bool{}}
				group := profitControlTestGroup(groupID, 0, 0)
				group.ProfitControlEnabled = tc.profit
				for i := range accounts {
					profitControlTestAccountWithRate(&accounts[i], 0.5)
				}
				if tc.routed {
					group.ModelRoutingEnabled = true
					group.ModelRouting = map[string][]int64{"gpt-5.1": {f}}
				}
				if tc.forceBusy || tc.wait {
					slots.acquireResults[f] = false
				}
				if tc.wait {
					slots.acquireResults[n] = false
				}
				if tc.highLoad {
					id := f
					if tc.routed {
						id = n
						accounts[1].Concurrency = 10
						accounts[1].LoadFactor = &factor
					}
					slots.loadMap = map[int64]*AccountLoadInfo{id: {AccountID: id, CurrentConcurrency: 1, LoadRate: 100}}
				}
				svc := newLegacySchedulerDecisionTestService(accounts, mode.batch, slots)
				svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService(mode.advanced, mode.weighted)
				ctx := profitControlTestCtx(group)
				const session = "binding-after-admission"
				require.NoError(t, svc.setStickySessionAccountID(ctx, &groupID, session, tc.sticky, time.Hour))
				got, _, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", session, "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
				require.NoError(t, err)
				require.NotNil(t, got)
				defer releaseLegacySchedulerDecisionSelection(got)
				require.Equal(t, !tc.wait, got.Acquired, "slot probes %v", tried)
				require.Equal(t, tc.wait, got.WaitPlan != nil)
				require.Contains(t, tried, tc.selected)
				require.Equal(t, tc.selected, got.Account.ID)
				if tc.wait {
					before, err := svc.getStickySessionAccountID(ctx, &groupID, session)
					require.NoError(t, err)
					require.Equal(t, tc.sticky, before)
					slots.acquireResults[got.Account.ID] = true
					slot, err := svc.tryAcquireAccountSlot(ctx, got.Account.ID, got.WaitPlan.MaxConcurrency)
					require.NoError(t, err)
					require.True(t, slot.Acquired)
					defer slot.ReleaseFunc()
				}
				admission := ContextWithSelectionProfitGate(ctx, got)
				if tc.profit {
					require.True(t, got.ProfitGateActive())
					_, veto, _ := svc.ProfitControlVetoLatest(admission, got.Account)
					require.False(t, veto)
				}
				// The WebSocket handler also binds after an eager acquisition.
				require.NoError(t, svc.BindStickySessionAfterProfitAdmission(admission, &groupID, session, got.Account.ID))
				bound, err := svc.getStickySessionAccountID(ctx, &groupID, session)
				require.NoError(t, err)
				require.Equal(t, tc.bound, bound)
			})
		}
	}
}

func TestForcePriorityGuardianWaitBeforeModelRouting(t *testing.T) {
	groupID := int64(38200)
	parent := "22222222-2222-4222-8222-222222222222"
	for _, advanced := range []string{"false", "true"} {
		t.Run(advanced, func(t *testing.T) {
			accounts := newLegacySchedulerDecisionTestAccounts(groupID, true)
			accounts[0].ForcePriority = true
			var probes []int64
			svc := newLegacySchedulerDecisionTestService(accounts, true, schedulerTestConcurrencyCache{acquiredIDs: &probes, acquireResults: map[int64]bool{accounts[0].ID: false}})
			svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService(advanced, "true")
			ctx := guardianAffinityTestContext(t, codexAutoReviewModel, "guardian", parent, "")
			ctx = context.WithValue(ctx, ctxkey.Group, &Group{ID: groupID, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true, ModelRoutingEnabled: true, ModelRouting: map[string][]int64{codexAutoReviewModel: {accounts[1].ID}}})
			require.NoError(t, svc.setStickySessionAccountID(ctx, &groupID, DeriveSessionHashFromSeed(parent), accounts[0].ID, time.Hour))
			got, d, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "child", codexAutoReviewModel, nil, OpenAIUpstreamTransportAny, false)
			require.NoError(t, err)
			require.NotNil(t, got)
			require.NotNil(t, got.WaitPlan)
			require.Equal(t, accounts[0].ID, got.WaitPlan.AccountID)
			require.Equal(t, openAIAccountScheduleLayerGuardianParent, d.Layer)
			require.Equal(t, []int64{accounts[0].ID}, probes)
		})
	}
}

func TestForcePriorityGrokBlockPreservesSticky(t *testing.T) {
	groupID := int64(986001)
	model := "grok-4.5"
	for _, advanced := range []string{"false", "true"} {
		for _, gate := range []string{"team", "model"} {
			t.Run(advanced+"/"+gate, func(t *testing.T) {
				accounts := newLegacySchedulerDecisionTestAccounts(groupID, true)
				for i := range accounts {
					accounts[i].ID = groupID + int64(i+1)
					accounts[i].Type = AccountTypeOAuth
					accounts[i].Platform = PlatformGrok
					accounts[i].Credentials = map[string]any{"model_mapping": map[string]any{model: model}}
				}
				force := &accounts[0]
				force.ForcePriority = true
				force.Credentials["team_id"] = "force-priority-regression"
				until := time.Now().Add(time.Hour)
				if gate == "team" {
					markGrokTeamModelRateLimit(force, model, until)
					t.Cleanup(func() { isGrokTeamModelRateLimited(force, model, until.Add(time.Hour)) })
				} else {
					markGrokModelQuotaBlock(force.ID, model, until)
					t.Cleanup(func() { isGrokModelQuotaBlocked(force.ID, model, until.Add(time.Hour)) })
				}
				var probes []int64
				svc := newLegacySchedulerDecisionTestService(accounts, true, schedulerTestConcurrencyCache{acquiredIDs: &probes})
				svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService(advanced)
				ctx := context.Background()
				require.NoError(t, svc.setStickySessionAccountID(ctx, &groupID, "grok-force", accounts[1].ID, time.Hour))
				got, decision, err := svc.SelectAccountWithSchedulerForCapability(ctx, &groupID, "", "grok-force", model, nil, OpenAIUpstreamTransportAny, "", false, false, true, PlatformGrok)
				require.NoError(t, err)
				require.NotNil(t, got)
				defer releaseLegacySchedulerDecisionSelection(got)
				require.Equal(t, accounts[1].ID, got.Account.ID)
				require.True(t, decision.StickySessionHit)
				require.Equal(t, []int64{accounts[1].ID}, probes)
			})
		}
	}
}

func TestForcePriorityCompactGates(t *testing.T) {
	groupID := int64(38100)
	for _, advanced := range []string{"true", "false"} {
		for _, tc := range []struct {
			name      string
			forceMode string
			wantIndex int
		}{
			{"unknown force before supported normal", "", 0},
			{"unsupported force skipped", OpenAICompactModeForceOff, 1},
		} {
			t.Run(advanced+"/"+tc.name, func(t *testing.T) {
				accounts := newLegacySchedulerDecisionTestAccounts(groupID, true)
				accounts[0].ForcePriority = true
				accounts[0].Extra["openai_compact_mode"] = tc.forceMode
				accounts[1].Extra["openai_compact_mode"] = OpenAICompactModeForceOn
				svc := newLegacySchedulerDecisionTestService(accounts, true, schedulerTestConcurrencyCache{})
				svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService(advanced, "true")
				ctx := context.Background()
				require.NoError(t, svc.setStickySessionAccountID(ctx, &groupID, "compact-force", accounts[1].ID, time.Hour))
				got, _, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "compact-force", "gpt-5.1", nil, OpenAIUpstreamTransportAny, true)
				require.NoError(t, err)
				require.NotNil(t, got)
				defer releaseLegacySchedulerDecisionSelection(got)
				require.Equal(t, accounts[tc.wantIndex].ID, got.Account.ID)
			})
		}
	}
}

func TestGatewayForcePrioritySpilloverKeepsSticky(t *testing.T) {
	groupID := int64(38421)
	session := "gateway-force-session"
	for _, batch := range []bool{false, true} {
		for _, tc := range []struct {
			name        string
			slots       map[int64]bool
			want, bound int64
			wait        bool
		}{
			{"available force preempts", nil, 1, 1, false},
			{"busy force keeps sticky", map[int64]bool{1: false}, 2, 2, false},
			{"busy sticky and force spill temporarily", map[int64]bool{1: false, 2: false}, 3, 2, false},
			{"group full waits on force", map[int64]bool{1: false, 2: false, 3: false}, 1, 2, true},
		} {
			mode := "sequential"
			if batch {
				mode = "batch"
			}
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				ctx := context.Background()
				repo := &mockAccountRepoForPlatform{accountsByID: map[int64]*Account{}}
				for id := int64(1); id <= 3; id++ {
					repo.accounts = append(repo.accounts, Account{ID: id, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, ForcePriority: id == 1})
				}
				for i := range repo.accounts {
					repo.accountsByID[repo.accounts[i].ID] = &repo.accounts[i]
				}
				cfg := testConfig()
				cfg.Gateway.Scheduling.LoadBatchEnabled = batch
				cache := &mockGatewayCacheForPlatform{sessionBindings: map[string]int64{session: 2}}
				svc := &GatewayService{cfg: cfg, accountRepo: repo, groupRepo: &mockGroupRepoForGateway{groups: map[int64]*Group{groupID: {ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true}}}, cache: cache, concurrencyService: NewConcurrencyService(&mockConcurrencyCache{acquireResults: tc.slots})}
				got, err := svc.SelectAccountWithLoadAwareness(ctx, &groupID, session, "", nil, "", 0)
				require.NoError(t, err)
				require.NotNil(t, got)
				defer releaseLegacySchedulerDecisionSelection(got)
				require.Equal(t, tc.want, got.Account.ID)
				require.Equal(t, tc.wait, got.WaitPlan != nil)
				require.Equal(t, tc.bound, cache.sessionBindings[session])
			})
		}
	}
}

func TestForcePriorityRouteOnAccountOnlyAndBoundResponse(t *testing.T) {
	groupID := int64(38100)
	accounts := newLegacySchedulerDecisionTestAccounts(groupID, true)
	accounts[0].ForcePriority = true
	const model = "gpt-5.1"
	const session = "response-owner"
	ctx := context.WithValue(context.Background(), ctxkey.Group, &Group{
		ID: groupID, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true, ModelRoutingEnabled: true,
		ModelRouting: map[string][]int64{model: {accounts[1].ID}},
	})
	for _, advanced := range []string{"true", "false"} {
		t.Run(advanced, func(t *testing.T) {
			var probes []int64
			svc := newLegacySchedulerDecisionTestService(accounts, true, schedulerTestConcurrencyCache{acquiredIDs: &probes, acquireResults: map[int64]bool{accounts[0].ID: false}})
			svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService(advanced, "true")
			require.NoError(t, svc.setStickySessionAccountID(ctx, &groupID, session, accounts[0].ID, time.Hour))
			account, err := svc.SelectAccountForModelWithExclusions(ctx, &groupID, session, model, nil)
			require.NoError(t, err)
			require.Equal(t, accounts[1].ID, account.ID)
			require.Empty(t, probes)
			const responseID = "resp_immutable_force"
			require.NoError(t, svc.getOpenAIWSStateStore().BindResponseAccount(ctx, groupID, responseID, accounts[0].ID, time.Hour))
			got, decision, err := svc.SelectAccountWithSchedulerForCapability(ctx, &groupID, responseID, session, model, nil, OpenAIUpstreamTransportResponsesWebsocketV2Ingress, OpenAIEndpointCapabilityChatCompletions, false, false, true)
			require.NoError(t, err)
			require.NotNil(t, got)
			require.NotNil(t, got.WaitPlan)
			require.Equal(t, accounts[0].ID, got.WaitPlan.AccountID)
			require.True(t, decision.StickyPreviousHit)
			require.Equal(t, []int64{accounts[0].ID}, probes)
		})
	}
}

func (c *schedulerTestGatewayCache) ReplaceSessionBinding(ctx context.Context, g int64, r StickyBindingReplacement) error {
	current, _ := c.GetSessionAccountID(ctx, g, r.Key)
	if current == r.ExpectedID {
		return c.SetSessionAccountID(ctx, g, r.Key, r.AccountID, r.TTL)
	}
	return nil
}

func TestForcePriorityNilStickyPrivacyFallback(t *testing.T) {
	const model = "claude-sonnet-4-5"
	groupID := int64(91)
	for _, routed := range []bool{false, true} {
		for _, mixed := range []bool{false, true} {
			group := &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true, RequirePrivacySet: true, ModelRoutingEnabled: routed, ModelRouting: map[string][]int64{model: {1, 2}}}
			repo := &mockAccountRepoForPlatform{accounts: []Account{{ID: 2, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, ForcePriority: true, GroupIDs: []int64{groupID}}}, accountsByID: map[int64]*Account{1: nil}}
			svc := &GatewayService{cfg: testConfig(), accountRepo: repo, groupRepo: &mockGroupRepoForGateway{groups: map[int64]*Group{groupID: group}}, cache: &mockGatewayCacheForPlatform{sessionBindings: map[string]int64{"session": 1}}}
			pick := svc.selectAccountForModelWithPlatform
			if mixed {
				pick = svc.selectAccountWithMixedScheduling
			}
			acc, err := pick(profitControlTestCtx(group), &groupID, "session", model, nil, PlatformAnthropic)
			require.NoError(t, err)
			require.EqualValues(t, 2, acc.ID)
		}
	}
}

type forceRegistrationCounter struct {
	SessionLimitCache
	calls int
}

func (c *forceRegistrationCounter) RegisterSession(context.Context, int64, string, int, time.Duration) (bool, error) {
	c.calls++
	return true, nil
}

func TestForcePriorityHydrationFailureReleasesWithoutRegistration(t *testing.T) {
	reg := &forceRegistrationCounter{}
	svc := &GatewayService{schedulerSnapshot: &SchedulerSnapshotService{}, sessionLimitCache: reg}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	account := &Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeOAuth, ForcePriority: true, Extra: map[string]any{"max_sessions": 1}}
	released := 0
	result, err := svc.prepareGatewaySelection(ctx, nil, "s", account, false, func() { released++ }, nil, nil)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, result)
	require.Equal(t, 1, released)
	require.Zero(t, reg.calls)
}

func TestForcePriorityDemotedBeforeDBRecheck(t *testing.T) {
	groupID := int64(38100)
	accounts := newLegacySchedulerDecisionTestAccounts(groupID, true)
	force := accounts[0]
	force.ForcePriority = true
	var released []int64
	svc := newLegacySchedulerDecisionTestService(accounts, true, schedulerTestConcurrencyCache{releasedIDs: &released})
	svc.schedulerSnapshot = &SchedulerSnapshotService{cache: &snapshotHydrationCache{snapshot: []*Account{&force, &accounts[1]}, accounts: map[int64]*Account{force.ID: &force, accounts[1].ID: &accounts[1]}}}
	svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true", "false")
	ctx := context.Background()
	const session = "demoted-force"
	require.NoError(t, svc.setStickySessionAccountID(ctx, &groupID, session, accounts[1].ID, time.Hour))
	sel, _, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", session, "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, sel)
	defer releaseLegacySchedulerDecisionSelection(sel)
	require.Equal(t, accounts[1].ID, sel.Account.ID)
	require.Contains(t, released, force.ID)
}

type forcePriorityAccountRepo struct {
	*mockAccountRepoForPlatform
	missingErr error
}

func (r *forcePriorityAccountRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	if account := r.accountsByID[id]; account != nil {
		return account, nil
	}
	return nil, r.missingErr
}

func TestGatewayForcePriorityFreshAdmission(t *testing.T) {
	groupID := int64(91)
	for _, batch := range []bool{false, true} {
		for _, wait := range []bool{false, true} {
			for _, state := range []string{"disabled", "demoted", "moved", "platform changed", "deleted", "nil record", "read failure", "canceled"} {
				t.Run(fmt.Sprintf("batch=%t/wait=%t/%s", batch, wait, state), func(t *testing.T) {
					force := Account{
						ID: 1, ForcePriority: true, Concurrency: 1, Platform: PlatformAnthropic,
						Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
						GroupIDs: []int64{groupID}, AccountGroups: []AccountGroup{{GroupID: groupID}},
						Extra: map[string]any{"max_sessions": 1},
					}
					normal := force
					normal.ID, normal.ForcePriority, normal.Extra = 2, false, nil
					fresh := force
					cached := &snapshotHydrationCache{
						snapshot: []*Account{&force, &normal},
						accounts: map[int64]*Account{1: &fresh, 2: &normal},
					}
					repo := &forcePriorityAccountRepo{
						mockAccountRepoForPlatform: &mockAccountRepoForPlatform{},
						missingErr:                 ErrAccountNotFound,
					}
					var wantErr error
					switch state {
					case "disabled":
						fresh.Status, fresh.Schedulable = StatusDisabled, false
					case "demoted":
						fresh.ForcePriority = false
					case "moved":
						fresh.GroupIDs, fresh.AccountGroups = nil, nil
					case "platform changed":
						fresh.Platform = PlatformGemini
					case "deleted", "nil record", "read failure", "canceled":
						delete(cached.accounts, force.ID)
						if state == "nil record" {
							repo.missingErr = nil
						}
						if state == "read failure" {
							wantErr = context.DeadlineExceeded
							repo.missingErr = wantErr
						}
						if state == "canceled" {
							wantErr = context.Canceled
							repo.missingErr = wantErr
						}
					}
					var releases []int64
					slots := schedulerTestConcurrencyCache{releasedIDs: &releases, acquireResults: map[int64]bool{}}
					if wait {
						slots.acquireResults[1], slots.acquireResults[2] = false, false
					}
					bindings := &mockGatewayCacheForPlatform{sessionBindings: map[string]int64{"s": normal.ID}}
					cfg := testConfig()
					cfg.Gateway.Scheduling.LoadBatchEnabled = batch
					group := &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true}
					groups := &mockGroupRepoForGateway{groups: map[int64]*Group{groupID: group}}
					reg := &forceRegistrationCounter{}
					svc := &GatewayService{
						cfg: cfg, groupRepo: groups, accountRepo: repo, sessionLimitCache: reg, cache: bindings,
						concurrencyService: NewConcurrencyService(slots),
						schedulerSnapshot:  &SchedulerSnapshotService{groupRepo: groups, accountRepo: repo, cache: cached},
					}
					res, err := svc.SelectAccountWithLoadAwareness(profitControlTestCtx(group), &groupID, "s", "", nil, "", 0)
					if wantErr != nil {
						require.ErrorIs(t, err, wantErr)
						require.Nil(t, res)
					} else {
						require.NoError(t, err)
						require.NotNil(t, res)
						defer releaseLegacySchedulerDecisionSelection(res)
						require.Equal(t, normal.ID, res.Account.ID)
						require.Equal(t, wait, res.WaitPlan != nil)
					}
					require.Equal(t, normal.ID, bindings.sessionBindings["s"])
					if !wait {
						require.Contains(t, releases, force.ID)
					}
					require.Zero(t, reg.calls)
				})
			}
		}
	}
}

func TestGatewayForcePriorityListFailureKeepsHealthySticky(t *testing.T) {
	groupID := int64(91)
	model := "claude-sonnet-4-5"
	group := &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true}
	acc := Account{ID: 2, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, AccountGroups: []AccountGroup{{GroupID: groupID}}}
	repo := &mockAccountRepoForPlatform{accountsByID: map[int64]*Account{2: &acc}, listPlatformFunc: func(context.Context, string) ([]Account, error) { return nil, context.DeadlineExceeded }}
	svc := &GatewayService{cfg: testConfig(), accountRepo: repo, groupRepo: &mockGroupRepoForGateway{groups: map[int64]*Group{groupID: group}}, cache: &mockGatewayCacheForPlatform{sessionBindings: map[string]int64{"s": 2}}}
	ctx := context.WithValue(profitControlTestCtx(group), ctxkey.ForcePlatform, PlatformAnthropic)
	for _, routed := range []bool{true, false} {
		group.ModelRoutingEnabled = routed
		group.ModelRouting = map[string][]int64{model: {2}}
		got, err := svc.SelectAccountWithLoadAwareness(ctx, &groupID, "s", model, nil, "", 0)
		require.NoError(t, err)
		require.Equal(t, acc.ID, got.Account.ID)
		require.True(t, got.Acquired)
		got.ReleaseFunc()
	}
}

func TestForcePriorityCachedFullStillProbesSlot(t *testing.T) {
	groupID := int64(38100)
	for _, weighted := range []string{"false", "true"} {
		for _, compact := range []bool{false, true} {
			t.Run(fmt.Sprintf("weighted=%s/compact=%t", weighted, compact), func(t *testing.T) {
				accounts := newLegacySchedulerDecisionTestAccounts(groupID, true)
				accounts[0].ForcePriority = true
				for i := range accounts {
					accounts[i].Extra["openai_compact_mode"] = OpenAICompactModeForceOn
				}
				force, normal := accounts[0].ID, accounts[1].ID
				var probes []int64
				slots := schedulerTestConcurrencyCache{
					acquiredIDs: &probes,
					loadMap:     map[int64]*AccountLoadInfo{force: {AccountID: force, CurrentConcurrency: 1, LoadRate: 100}},
				}
				svc := newLegacySchedulerDecisionTestService(accounts, true, slots)
				svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true", weighted)
				ctx := context.Background()
				const session = "cached-full-force"
				require.NoError(t, svc.setStickySessionAccountID(ctx, &groupID, session, normal, time.Hour))
				got, _, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", session, "gpt-5.1", nil, OpenAIUpstreamTransportAny, compact)
				require.NoError(t, err)
				require.NotNil(t, got)
				defer releaseLegacySchedulerDecisionSelection(got)
				require.Equal(t, force, got.Account.ID, "slot probes %v", probes)
				require.True(t, got.Acquired)
				require.Equal(t, []int64{force}, probes)
			})
		}
	}
}

func TestForcePriorityWaitRechecksTier(t *testing.T) {
	groupID := int64(38100)
	for _, weighted := range []string{"false", "true"} {
		for _, subscription := range []string{"false", "true"} {
			for _, compact := range []bool{false, true} {
				for _, remainingForce := range []bool{false, true} {
					t.Run(fmt.Sprintf("weighted=%s/subscription=%s/compact=%t/force=%t", weighted, subscription, compact, remainingForce), func(t *testing.T) {
						accounts := newLegacySchedulerDecisionTestAccounts(groupID, true)
						accounts[1].ForcePriority = remainingForce
						for i := range accounts {
							accounts[i].Extra["openai_compact_mode"] = OpenAICompactModeForceOn
						}
						staleForce := accounts[0]
						staleForce.ForcePriority = true
						slots := schedulerTestConcurrencyCache{acquireResults: map[int64]bool{accounts[0].ID: false, accounts[1].ID: false}}
						svc := newLegacySchedulerDecisionTestService(accounts, true, slots)
						svc.cfg.Gateway.OpenAIWS.LBTopK = 1
						svc.schedulerSnapshot = &SchedulerSnapshotService{cache: &snapshotHydrationCache{
							snapshot: []*Account{&staleForce, &accounts[1]},
							accounts: map[int64]*Account{staleForce.ID: &staleForce, accounts[1].ID: &accounts[1]},
						}}
						svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true", weighted, subscription)
						got, _, err := svc.SelectAccountWithScheduler(context.Background(), &groupID, "", "", "gpt-5.1", nil, OpenAIUpstreamTransportAny, compact)
						require.NoError(t, err)
						require.NotNil(t, got)
						require.NotNil(t, got.WaitPlan)
						want := accounts[0].ID
						if remainingForce {
							want = accounts[1].ID
						}
						require.Equal(t, want, got.WaitPlan.AccountID)
						require.Equal(t, remainingForce, got.Account.ForcePriority)
					})
				}
			}
		}
	}
}

func TestGatewayForcePriorityWaitBindsAfterAdmission(t *testing.T) {
	groupID := int64(38421)
	const session = "gateway-force-wait"
	for _, batch := range []bool{false, true} {
		for _, routed := range []bool{false, true} {
			t.Run(fmt.Sprintf("batch=%t/routed=%t", batch, routed), func(t *testing.T) {
				ctx := context.WithValue(context.Background(), openAIProfitControlGateCtxKey{}, &openAIProfitControlGate{
					groupID: groupID, platform: PlatformAnthropic, threshold: 1,
				})
				repo := &mockAccountRepoForPlatform{accountsByID: map[int64]*Account{}}
				for id := int64(1); id <= 2; id++ {
					account := Account{
						ID: id, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive,
						Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID},
						AccountGroups: []AccountGroup{{GroupID: groupID}}, ForcePriority: id == 1,
					}
					profitControlTestAccountWithRate(&account, 0.5)
					repo.accounts = append(repo.accounts, account)
				}
				for i := range repo.accounts {
					repo.accountsByID[repo.accounts[i].ID] = &repo.accounts[i]
				}
				cfg := testConfig()
				cfg.Gateway.Scheduling.LoadBatchEnabled = batch
				group := &Group{
					ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true,
					ModelRoutingEnabled: routed, ModelRouting: map[string][]int64{"claude-sonnet-4-5": {1, 2}},
				}
				cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{session: 2}}
				slots := schedulerTestConcurrencyCache{acquireResults: map[int64]bool{1: false, 2: false}}
				svc := &GatewayService{
					cfg: cfg, accountRepo: repo, cache: cache,
					groupRepo:          &mockGroupRepoForGateway{groups: map[int64]*Group{groupID: group}},
					concurrencyService: NewConcurrencyService(slots),
				}
				got, err := svc.SelectAccountWithLoadAwareness(ctx, &groupID, session, "claude-sonnet-4-5", nil, "", 0)
				require.NoError(t, err)
				require.NotNil(t, got)
				require.NotNil(t, got.WaitPlan)
				require.EqualValues(t, 1, got.WaitPlan.AccountID)
				require.True(t, got.ProfitGateActive())
				require.EqualValues(t, 2, cache.sessionBindings[session])
				slots.acquireResults[got.Account.ID] = true
				slot, err := svc.tryAcquireAccountSlot(ctx, got.Account.ID, got.WaitPlan.MaxConcurrency)
				require.NoError(t, err)
				require.True(t, slot.Acquired)
				defer slot.ReleaseFunc()
				admission := ContextWithSelectionProfitGate(ctx, got)
				_, veto, _ := svc.GatewayProfitControlVetoLatest(admission, got.Account)
				require.False(t, veto)
				require.NoError(t, svc.BindStickySessionAfterProfitAdmission(admission, &groupID, session, got.Account.ID))
				require.EqualValues(t, 1, cache.sessionBindings[session])
			})
		}
	}
}

func TestGatewayForcePriorityMissingOnlyCandidate(t *testing.T) {
	groupID := int64(91)
	for _, batch := range []bool{false, true} {
		for _, wait := range []bool{false, true} {
			t.Run(fmt.Sprintf("batch=%t/wait=%t", batch, wait), func(t *testing.T) {
				force := Account{
					ID: 1, ForcePriority: true, Concurrency: 1, Platform: PlatformAnthropic,
					Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
					GroupIDs: []int64{groupID}, Extra: map[string]any{"max_sessions": 1},
				}
				cfg := testConfig()
				cfg.Gateway.Scheduling.LoadBatchEnabled = batch
				group := &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true}
				groups := &mockGroupRepoForGateway{groups: map[int64]*Group{groupID: group}}
				repo := &forcePriorityAccountRepo{mockAccountRepoForPlatform: &mockAccountRepoForPlatform{}, missingErr: ErrAccountNotFound}
				var released []int64
				slots := schedulerTestConcurrencyCache{releasedIDs: &released, acquireResults: map[int64]bool{force.ID: !wait}}
				reg := &forceRegistrationCounter{}
				cache := &mockGatewayCacheForPlatform{sessionBindings: map[string]int64{}}
				svc := &GatewayService{
					cfg: cfg, groupRepo: groups, accountRepo: repo, cache: cache, sessionLimitCache: reg,
					concurrencyService: NewConcurrencyService(slots),
					schedulerSnapshot: &SchedulerSnapshotService{
						groupRepo: groups, accountRepo: repo,
						cache: &snapshotHydrationCache{snapshot: []*Account{&force}},
					},
				}
				got, err := svc.SelectAccountWithLoadAwareness(profitControlTestCtx(group), &groupID, "s", "", nil, "", 0)
				require.ErrorIs(t, err, ErrNoAvailableAccounts)
				require.Nil(t, got)
				require.Zero(t, reg.calls)
				require.Empty(t, cache.sessionBindings)
				if !wait {
					require.Equal(t, []int64{force.ID}, released)
				}
			})
		}
	}
}

type forcePriorityConcurrencyCache struct {
	schedulerTestConcurrencyCache
	limits []int
}

func (c *forcePriorityConcurrencyCache) AcquireAccountSlot(ctx context.Context, id int64, limit int, requestID string) (bool, error) {
	c.limits = append(c.limits, limit)
	return c.schedulerTestConcurrencyCache.AcquireAccountSlot(ctx, id, limit, requestID)
}

func TestGatewayForcePrioritySequentialReacquiresFreshConcurrency(t *testing.T) {
	groupID := int64(91)
	force := Account{
		ID: 1, ForcePriority: true, Concurrency: 2, Platform: PlatformAnthropic,
		Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
		GroupIDs: []int64{groupID}, Extra: map[string]any{"max_sessions": 1},
	}
	fresh := force
	fresh.Concurrency = 1
	group := &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true}
	groups := &mockGroupRepoForGateway{groups: map[int64]*Group{groupID: group}}
	var released []int64
	slots := &forcePriorityConcurrencyCache{schedulerTestConcurrencyCache: schedulerTestConcurrencyCache{releasedIDs: &released}}
	reg := &forceRegistrationCounter{}
	cache := &mockGatewayCacheForPlatform{sessionBindings: map[string]int64{}}
	svc := &GatewayService{
		cfg: testConfig(), groupRepo: groups, sessionLimitCache: reg, cache: cache,
		concurrencyService: NewConcurrencyService(slots),
		schedulerSnapshot: &SchedulerSnapshotService{
			groupRepo: groups,
			cache:     &snapshotHydrationCache{snapshot: []*Account{&force}, accounts: map[int64]*Account{force.ID: &fresh}},
		},
	}
	got, err := svc.SelectAccountWithLoadAwareness(profitControlTestCtx(group), &groupID, "s", "", nil, "", 0)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.True(t, got.Acquired)
	require.Same(t, &fresh, got.Account)
	require.Equal(t, []int{2, 1}, slots.limits)
	require.Equal(t, []int64{force.ID}, released)
	require.Equal(t, 1, reg.calls)
	require.Equal(t, force.ID, cache.sessionBindings["s"])
	got.ReleaseFunc()
	require.Equal(t, []int64{force.ID, force.ID}, released)
}
