package media

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestParseRouteTuning(t *testing.T) {
	got := parseRouteTuning(map[string]string{
		RouteTimeoutKeyPrefix + "fal/seedream-v5-lite":     "150",
		RouteTimeoutKeyPrefix + "fal/nano-banana-2":        "5", // below the floor: refused
		RouteTimeoutKeyPrefix + "fal/kling-v3-pro":         "soon",
		RouteFallbackKeyPrefix + "higgsfield/recraft-v4.1": "false",
		RouteFallbackKeyPrefix + "fal/nano-banana-2":       "maybe",
		"media.route.poster_standard":                      "bytedance/seedream/v6/lite/text-to-image",
	}, nil)
	if got["fal/seedream-v5-lite"].Timeout != 150*time.Second {
		t.Fatalf("seedream timeout = %v", got["fal/seedream-v5-lite"].Timeout)
	}
	if _, ok := got["fal/kling-v3-pro"]; ok {
		t.Fatal("a non-number timeout must be refused")
	}
	if got["fal/nano-banana-2"].Timeout != 0 || got["fal/nano-banana-2"].Fallback != nil {
		t.Fatalf("out-of-range and bad flag must be refused: %+v", got["fal/nano-banana-2"])
	}
	if f := got["higgsfield/recraft-v4.1"].Fallback; f == nil || *f {
		t.Fatal("recraft fallback flag should read false")
	}
}

func TestTunedRouteConfigAndLearnedTimes(t *testing.T) {
	t.Cleanup(func() { SetRouteModelSource(nil, nil) })
	model := "bytedance/seedream/v5/lite/text-to-image"
	settings := map[string]string{
		"media.route.poster_standard":                      model,
		RouteTimeoutKeyPrefix + "fal/seedream-v5-lite":     "90",
		RouteFallbackKeyPrefix + "higgsfield/recraft-v4.1": "false",
	}
	SetRouteModelSource(func(context.Context) RouteModels { return RouteModelsFromSettings(settings, nil, nil) }, nil)
	key := "fal/seedream-v5-lite"
	routeTimesMu.Lock()
	delete(routeTimes, key)
	routeTimesMu.Unlock()

	rt := tunedRoute(context.Background(), Route{Key: key, Timeout: 60 * time.Second})
	if rt.Timeout != 90*time.Second {
		t.Fatalf("configured cap = %v, want 90s", rt.Timeout)
	}
	if fb := tunedRoute(context.Background(), Route{Key: "higgsfield/recraft-v4.1", Fallback: true}); fb.Fallback {
		t.Fatal("configured fallback=false must win over the code default")
	}

	// A measured 65 s attempt raises the cap to twice that.
	observeAttempt(context.Background(), rt, 65*time.Second, nil, false)
	if got := tunedRoute(context.Background(), Route{Key: key, Timeout: 60 * time.Second}).Timeout; got != 130*time.Second {
		t.Fatalf("learned cap = %v, want 130s", got)
	}

	// A new model version starts the measurement over: the configured cap is back in force.
	settings["media.route.poster_standard"] = "bytedance/seedream/v6/lite/text-to-image"
	if got := tunedRoute(context.Background(), Route{Key: key, Timeout: 60 * time.Second}).Timeout; got != 90*time.Second {
		t.Fatalf("after a model change cap = %v, want 90s", got)
	}

	// An attempt cut by its own cap counts as half again the cap.
	rt = tunedRoute(context.Background(), Route{Key: key, Timeout: 60 * time.Second})
	observeAttempt(context.Background(), rt, rt.Timeout, fmt.Errorf("fal: job x did not finish in time: %w", context.DeadlineExceeded), false)
	if got := tunedRoute(context.Background(), Route{Key: key, Timeout: 60 * time.Second}).Timeout; got != 270*time.Second {
		t.Fatalf("after a timeout cap = %v, want 270s", got)
	}
}
