package apiv1

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/brandon-relentnet/nationcam/api/internal/radar"
)

// Weather radar for a map one can pan and zoom (DAN-646). The two operations
// beside it answer a finished picture around the location; these answer the
// echo strengths over a wide area, for whoever draws a map. The area is whole
// degrees and the same for every location in a square degree, so neither it
// nor what is asked of NOAA says where the location is. It is also all there
// is: a map panned to its edge has nothing further to ask for.

// RadarMapBounds is an area of the map, in degrees.
type RadarMapBounds struct {
	South int `json:"south" example:"26"`
	West  int `json:"west" example:"-99"`
	North int `json:"north" example:"33"`
	East  int `json:"east" example:"-90"`
}

// RadarMapGrid says how to read a frame's pixels.
type RadarMapGrid struct {
	Bounds   RadarMapBounds `json:"bounds" doc:"The area every frame covers, edge to edge"`
	WidthPx  int            `json:"width_px" example:"900"`
	HeightPx int            `json:"height_px" example:"700"`
	FloorDBZ float64        `json:"floor_dbz" doc:"A pixel of value v (1 to 255) is an echo of floor_dbz + v * step_dbz. 0 is no echo seen" example:"-32"`
	StepDBZ  float64        `json:"step_dbz" example:"0.5"`
}

// RadarMapShade is one mark of the map's colour scale.
type RadarMapShade struct {
	DBZ     int     `json:"dbz" doc:"Echo strength in dBZ: higher is heavier precipitation"`
	Color   string  `json:"color" example:"#49b071"`
	Opacity float64 `json:"opacity" doc:"How much of the map this covers, 0 to 1"`
}

type siteRadarMapOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         struct {
		Data   []RadarFrame    `json:"data" doc:"Oldest first; the last one is the newest there is"`
		Grid   RadarMapGrid    `json:"grid"`
		Site   Coordinates     `json:"site" doc:"Where the location is"`
		Scale  []RadarMapShade `json:"scale" doc:"NationCam's own colours for these strengths, straight between the marks; nothing is drawn below the first. The strengths are NOAA's"`
		Source string          `json:"source" doc:"The credit to show with the map" example:"Radar: NOAA/National Weather Service"`
	}
}

func pngResponse(what string) map[string]*huma.Response {
	return map[string]*huma.Response{"200": {
		Description: what,
		Content:     map[string]*huma.MediaType{"image/png": {Schema: &huma.Schema{Type: "string", Format: "binary"}}},
	}}
}

func registerSiteRadarMap(api huma.API, d Deps, what, who string) {
	huma.Register(api, huma.Operation{
		OperationID: "get-location-radar-map",
		Method:      http.MethodGet,
		Path:        "/locations/{location_id}/radar/map",
		Summary:     "Get the last hour's weather radar over a wide area around one of an account's locations, for a map",
		Description: "The frames of a loop, the area they cover (at least 200 miles from the location to each side where NOAA's mosaic reaches that far), how to read an echo strength from a pixel, and the colours to draw them in. " +
			"Every frame covers the same area, so a map drawn from them can be panned and zoomed without asking for more. The ground to draw it on is `get-map-style`." + what + who,
		Tags:     []string{tagSite},
		Security: requires(scopeReadWeather),
	}, func(ctx context.Context, in *locationPath) (*siteRadarMapOutput, error) {
		site, err := d.siteLocation(ctx, in.LocationID)
		if err != nil {
			return nil, err
		}
		if d.Radar == nil {
			return nil, radarOff(ctx)
		}
		area, err := radar.MapArea(site.Lat, site.Lng)
		if err != nil {
			return nil, radarFail(ctx, err)
		}
		times, err := d.Radar.Frames(ctx, site.Lat, site.Lng)
		if err != nil {
			return nil, radarFail(ctx, err)
		}
		out := &siteRadarMapOutput{CacheControl: sitePrivateCache}
		b := &out.Body
		b.Data = make([]RadarFrame, 0, len(times))
		for _, t := range times {
			b.Data = append(b.Data, RadarFrame{Time: t.UTC(),
				URL: fmt.Sprintf("%s/locations/%d/radar/map/%s.png", PublicPath, site.LocationID, t.UTC().Format(radarTime))})
		}
		w, h := area.Size()
		b.Grid = RadarMapGrid{Bounds: RadarMapBounds(area.Box), WidthPx: w, HeightPx: h, FloorDBZ: radar.MapFloorDBZ, StepDBZ: radar.MapStepDBZ}
		b.Site = Coordinates{Lat: site.Lat, Lng: site.Lng}
		for _, s := range radar.MapScale {
			b.Scale = append(b.Scale, RadarMapShade(s))
		}
		b.Source = radar.Credit
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-location-radar-map-frame",
		Method:      http.MethodGet,
		Path:        "/locations/{location_id}/radar/map/{file}",
		Summary:     "Get one frame of the wide weather radar around one of an account's locations",
		Description: "Echo strengths as a grey PNG, not a picture to look at: `grid` in `get-location-radar-map` says what area it covers and what a pixel's value means. " +
			"North is up and pixels are even in latitude and longitude (EPSG:4326), a hundred to a degree. 0 is no echo, which includes places no radar sees (behind mountains, far from a radar). " +
			"Use the `url` from the list; any other time answers 404. Calls count towards the credential's requests a minute like any other; a loop is about 13." + what + who,
		Tags:      []string{tagSite},
		Security:  requires(scopeReadWeather),
		Responses: pngResponse("The echo strengths, as a grey PNG"),
	}, func(ctx context.Context, in *siteRadarFrameInput) (*pngOutput, error) {
		site, err := d.siteLocation(ctx, in.LocationID)
		if err != nil {
			return nil, err
		}
		if d.Radar == nil {
			return nil, radarOff(ctx)
		}
		at, err := radarFileTime(in.File)
		if err != nil {
			return nil, radarFail(ctx, err)
		}
		b, err := d.Radar.MapPicture(ctx, site.Lat, site.Lng, at)
		if err != nil {
			return nil, radarFail(ctx, err)
		}
		return &pngOutput{ContentType: "image/png", CacheControl: radarFrameCache, Body: b}, nil
	})
}

func radarOff(ctx context.Context) error {
	return fail(ctx, http.StatusServiceUnavailable, "weather radar is not available on this server")
}

// radarFileTime reads the time out of a frame's file name.
func radarFileTime(file string) (time.Time, error) {
	stem, isPNG := strings.CutSuffix(file, ".png")
	at, err := time.Parse(radarTime, stem)
	if !isPNG || err != nil {
		return time.Time{}, radar.ErrNoFrame
	}
	return at, nil
}
