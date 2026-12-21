package apiv1

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"
)

// Passes for the weather service (DAN-650). weather.nationcam.com serves the
// map under our weather screens and knows nobody; it answers a request that
// carries a pass made here and refuses the rest. The two services share a key
// (WEATHER_SIGNING_KEY) and never call each other: weather/pass.go is the
// other half, and both tests hold the same worked example.
const (
	weatherPassHeader = "X-Weather-Pass"
	// WeatherPassTTL is how long a pass works. The weather service refuses
	// one that claims longer, so change it in both places.
	WeatherPassTTL = 10 * time.Minute
)

// WeatherPass opens the weather service for a few minutes.
type WeatherPass struct {
	Pass       string    `json:"pass" doc:"Send this as it is"`
	Header     string    `json:"header" doc:"The request header to send it in. Never put it in an address" example:"X-Weather-Pass"`
	ExpiresAt  time.Time `json:"expires_at" doc:"When it stops working"`
	TTLSeconds int       `json:"ttl_seconds" doc:"The same from now, for a caller whose clock may be off" example:"600"`
}

type weatherPassOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         WeatherPass
}

func registerWeatherPass(api huma.API, d Deps) {
	huma.Register(api, huma.Operation{
		OperationID: "get-weather-pass",
		Method:      http.MethodGet,
		Path:        "/weather/pass",
		Summary:     "Get a pass for the weather service",
		Description: "The weather service (https://weather.nationcam.com) serves the base map NationCam's weather is drawn on. It answers only requests that carry a pass, in the header named here. " +
			"A pass works for ten minutes and any number of requests; ask for another a minute before it runs out, or when the service answers 401. " +
			"It says nothing about who asked for it. 503 when this server gives out no passes: ask the weather service without one.",
		Tags:     []string{tagSite},
		Security: requires(scopeReadWeather),
	}, func(ctx context.Context, _ *struct{}) (*weatherPassOutput, error) {
		if d.WeatherKey == "" {
			return nil, fail(ctx, http.StatusServiceUnavailable, "this server gives out no passes for the weather service")
		}
		now := time.Now
		if d.Now != nil {
			now = d.Now
		}
		exp := now().Add(WeatherPassTTL).Truncate(time.Second)
		return &weatherPassOutput{CacheControl: "no-store", Body: WeatherPass{
			Pass: weatherPass(d.WeatherKey, exp), Header: weatherPassHeader,
			ExpiresAt: exp.UTC(), TTLSeconds: int(WeatherPassTTL / time.Second),
		}}, nil
	})
}

// weatherPass is "{exp}.{signature}": the second it runs out, signed.
func weatherPass(key string, exp time.Time) string {
	at := strconv.FormatInt(exp.Unix(), 10)
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte("nc-weather-v1\n" + at))
	return at + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}
