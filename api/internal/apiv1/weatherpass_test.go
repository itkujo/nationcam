package apiv1

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
)

// The worked example the weather service checks (weather/pass_test.go).
const (
	examplePassKey = "0123456789abcdef0123456789abcdef"
	examplePassAt  = 1_800_000_600
	examplePass    = "1800000600.IA9WN_3b_wl7J_UpqsrPgd-Ca83oiqivvouy-cguNK0"
)

func TestWeatherPass(t *testing.T) {
	store := newFakeStore()
	seedCameras(store)
	now := time.Unix(examplePassAt, 0).Add(-WeatherPassTTL)
	var spec huma.API
	h := routerFor(t, Deps{Store: store, WeatherKey: examplePassKey, SiteKey: "k", Now: func() time.Time { return now }}, &spec)

	reads, not := mustCreate(t, h, scopeReadWeather).Token, mustCreate(t, h, "read:locations").Token
	for who, c := range map[string]struct {
		headers map[string]string
		status  int
	}{
		"a member":                  {as("alice"), 200},
		"anyone signed in":          {as("stranger"), 200},
		"staff":                     {staff(), 200},
		"a token with read:weather": {bearer(reads), 200},
		"a token without":           {bearer(not), 403},
		"the website's credential":  {bearer("nc_site_k"), 403},
		"nobody":                    {nil, 401},
	} {
		rec := call(t, h, http.MethodGet, "/v1/weather/pass", c.headers, nil)
		if rec.Code != c.status {
			t.Errorf("%s: %d %s", who, rec.Code, rec.Body.String())
			continue
		}
		if c.status != 200 {
			continue
		}
		got := decode[WeatherPass](t, rec.Body.Bytes())
		if got != (WeatherPass{Pass: examplePass, Header: "X-Weather-Pass", ExpiresAt: time.Unix(examplePassAt, 0).UTC(), TTLSeconds: 600}) ||
			rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %+v %q", who, got, rec.Header().Get("Cache-Control"))
		}
	}

	op := spec.OpenAPI().Paths["/weather/pass"].Get
	if op == nil || op.OperationID != "get-weather-pass" || !slices.Equal(op.Security[0][securityScheme], []string{scopeReadWeather}) || op.Metadata["session_only"] == true {
		t.Errorf("in the spec: %+v", op)
	}

	off := routerFor(t, Deps{Store: store})
	if rec := call(t, off, http.MethodGet, "/v1/weather/pass", as("alice"), nil); rec.Code != 503 || !strings.Contains(rec.Body.String(), "unavailable") {
		t.Errorf("no key: %d %s", rec.Code, rec.Body.String())
	}
}
