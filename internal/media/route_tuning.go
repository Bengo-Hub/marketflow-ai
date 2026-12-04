package media

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
)

// Route tuning (owner, 2026-12-05): models and their speeds change, so a route's time cap and
// whether it waits behind the other routes as a fallback are settings, not code. Both live in the
// same platform ProviderSetting as the route models (media/routes), one key per route key:
//
//	media.route.timeout_s.<route key>  seconds one attempt may take (10 to 900)
//	media.route.fallback.<route key>   "true" or "false"
//
// A key that is not set keeps the route's code default. On top of that, every route learns how
// long its current model really takes: the cap in force is never below twice the measured time,
// so a slower new model version does not get its finished work thrown away. The measurement
// starts over when the route's model id changes (Sync models upgrades it, or the owner picks
// another), and Sync models also clears that route's two keys, so the fallback criteria reset
// with the model.
const (
	RouteTimeoutKeyPrefix  = "media.route.timeout_s."
	RouteFallbackKeyPrefix = "media.route.fallback."
)

// Bounds for a configured or learned cap: below the floor a healthy model fails, above the
// ceiling a stuck job holds a render slot too long.
const (
	minRouteTimeout = 10 * time.Second
	maxRouteTimeout = 15 * time.Minute
)

// RouteTuning is one route's configured overrides; zero values keep the code default.
type RouteTuning struct {
	Timeout  time.Duration
	Fallback *bool
}

// parseRouteTuning reads the per-route keys from the media/routes settings. A value that is not
// a number in range, or not a flag, is refused and logged like a bad model id.
func parseRouteTuning(settings map[string]string, logger *zap.Logger) map[string]RouteTuning {
	out := map[string]RouteTuning{}
	for k, raw := range settings {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		switch {
		case strings.HasPrefix(k, RouteTimeoutKeyPrefix):
			route := strings.TrimPrefix(k, RouteTimeoutKeyPrefix)
			secs, err := strconv.Atoi(v)
			d := time.Duration(secs) * time.Second
			if route == "" || err != nil || d < minRouteTimeout || d > maxRouteTimeout {
				warnBadRoute(logger, k, v, "not a whole number of seconds from 10 to 900")
				continue
			}
			t := out[route]
			t.Timeout = d
			out[route] = t
		case strings.HasPrefix(k, RouteFallbackKeyPrefix):
			route := strings.TrimPrefix(k, RouteFallbackKeyPrefix)
			var b bool
			switch strings.ToLower(v) {
			case "true", "on", "yes", "1":
				b = true
			case "false", "off", "no", "0":
				b = false
			default:
				warnBadRoute(logger, k, v, "not true or false")
				continue
			}
			if route == "" {
				continue
			}
			t := out[route]
			t.Fallback = &b
			out[route] = t
		}
	}
	if len(out) == 0 {
		return nil // nothing configured: a RouteModels with no tuning stays the zero value
	}
	return out
}

// routeModelID is the configured model id behind a route key ("" when the route has no model
// slot or runs its default), so learned timings start over when it changes.
func routeModelID(m RouteModels, key string) string {
	switch key {
	case "fal/seedream-v5-lite":
		return m.PosterStandard
	case "fal/nano-banana-pro":
		return m.PosterPremium
	case "fal/kling-v3-pro":
		return m.VideoPremium
	case "fal/hailuo-2.3-fast":
		return m.VideoStandard
	case "fal/creatify-boreal":
		return m.Presenter
	case "fal/veed-fabric":
		return m.PresenterFabric
	}
	return ""
}

// routeTimes are the measured attempt times per route: an exponentially weighted mean in
// seconds, tied to the model id it was measured on.
type routeTime struct {
	model string
	mean  float64
}

var (
	routeTimesMu sync.Mutex
	routeTimes   = map[string]*routeTime{}
)

// recordRouteTime adds one measured attempt time for a route on the model now in force.
func recordRouteTime(key, model string, d time.Duration) {
	if d <= 0 {
		return
	}
	routeTimesMu.Lock()
	defer routeTimesMu.Unlock()
	rt := routeTimes[key]
	if rt == nil || rt.model != model {
		routeTimes[key] = &routeTime{model: model, mean: d.Seconds()}
		return
	}
	rt.mean = 0.7*rt.mean + 0.3*d.Seconds()
}

// learnedTimeout is twice the measured time on the current model, or 0 with no measurement.
func learnedTimeout(key, model string) time.Duration {
	routeTimesMu.Lock()
	defer routeTimesMu.Unlock()
	rt := routeTimes[key]
	if rt == nil || rt.model != model {
		return 0
	}
	return time.Duration(2 * rt.mean * float64(time.Second))
}

// tunedRoute applies the configured tuning and the learned time to a route.
func tunedRoute(ctx context.Context, rt Route) Route {
	m := currentRouteModels(ctx)
	if t, ok := m.Tuning[rt.Key]; ok {
		if t.Timeout > 0 {
			rt.Timeout = t.Timeout
		}
		if t.Fallback != nil {
			rt.Fallback = *t.Fallback
		}
	}
	if l := learnedTimeout(rt.Key, routeModelID(m, rt.Key)); l > rt.Timeout {
		rt.Timeout = l
	}
	if rt.Timeout > maxRouteTimeout {
		rt.Timeout = maxRouteTimeout
	}
	return rt
}

// observeAttempt records how long a route's attempt ran. A success is a sample as it stands; an
// attempt cut by its own cap (not the caller's budget) took longer than the cap, so it counts as
// half again the cap and the next attempt waits longer.
func observeAttempt(ctx context.Context, rt Route, took time.Duration, err error, callerGaveUp bool) {
	model := routeModelID(currentRouteModels(ctx), rt.Key)
	switch {
	case err == nil:
		recordRouteTime(rt.Key, model, took)
	case !callerGaveUp && errors.Is(err, context.DeadlineExceeded) && rt.Timeout > 0 && took >= rt.Timeout-time.Second:
		recordRouteTime(rt.Key, model, rt.Timeout*3/2)
	}
}
