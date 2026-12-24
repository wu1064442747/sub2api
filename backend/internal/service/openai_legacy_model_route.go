package service

import (
	"context"
	"sort"
	"strconv"
	"strings"
)

type openAIModelRouteKey struct{}

type openAIModelRoute struct {
	primary int64
	standby int64
}

// A route can only reorder eligible accounts. It cannot add an account to the
// group, revive a failed candidate or override a response's original owner.
func (s *OpenAIGatewayService) legacyOpenAIModelRoute(ctx context.Context, groupID *int64, platform, model string, image OpenAIImagesCapability) (openAIModelRoute, bool) {
	if s.cfg == nil || s.cfg.Gateway.Scheduling.OpenAIModelRoute == "" || groupID == nil ||
		*groupID <= 0 || platform != PlatformOpenAI || image != "" || model == "" || openAICompositePoolActive(ctx) {
		return openAIModelRoute{}, false
	}
	parts := strings.Split(s.cfg.Gateway.Scheduling.OpenAIModelRoute, ":")
	if len(parts) != 4 || parts[0] != strconv.FormatInt(*groupID, 10) || parts[1] != model {
		return openAIModelRoute{}, false
	}
	primary, err := strconv.ParseInt(parts[2], 10, 64)
	standby, err2 := strconv.ParseInt(parts[3], 10, 64)
	if err != nil || err2 != nil || primary <= 0 || standby <= 0 || primary == standby {
		return openAIModelRoute{}, false
	}
	return openAIModelRoute{primary: primary, standby: standby}, true
}

// Preserve the normal order for any additional accounts. Do not change shared
// account snapshots or the priority seen by other groups and models.
func orderOpenAIModelRoute[T any](ctx context.Context, entries []T, id func(T) int64) {
	route, ok := ctx.Value(openAIModelRouteKey{}).(openAIModelRoute)
	if !ok {
		return
	}
	rank := func(account int64) int {
		switch account {
		case route.primary:
			return 0
		case route.standby:
			return 1
		default:
			return 2
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return rank(id(entries[i])) < rank(id(entries[j]))
	})
}

func openAIModelRouteAccountID(a *Account) int64 { return a.ID }
