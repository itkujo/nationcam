package apiv1

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/brandon-relentnet/nationcam/api/internal/radar"
)

// Weather radar around a location (DAN-641). The access rule is the other
// readings' (siteLocation). NOAA is asked for a whole grid cell of the map,
// never for the location: see internal/radar.

// radarTime is a frame's time in its address.
const radarTime = "20060102T150405Z"

// radarFrameCache: a frame never changes once it is out.
const radarFrameCache = "private, max-age=3600"

// RadarFrame is one picture of the loop.
type RadarFrame struct {
	Time time.Time `json:"time" doc:"When the radars saw this"`
	URL  string    `json:"url" doc:"The picture (PNG), read with the same credential" example:"/api/v1/locations/7/radar/frames/20270301T115400Z.png"`
}

// RadarPicture is what is needed to draw on a frame. It is the same for every
// frame and every location.
type RadarPicture struct {
	WidthPx       int     `json:"width_px" example:"480"`
	HeightPx      int     `json:"height_px" example:"480"`
	MilesPerPixel float64 `json:"miles_per_pixel" doc:"The same in every direction: a circle of 30 miles is a circle of 30 / miles_per_pixel pixels. North is up"`
	SiteX         float64 `json:"site_x" doc:"Where the location is, in pixels from the left edge"`
	SiteY         float64 `json:"site_y" doc:"Where the location is, in pixels from the top edge"`
}

// RadarShade is one mark of the colour scale.
type RadarShade struct {
	DBZ   int    `json:"dbz" doc:"Echo strength in dBZ: higher is heavier precipitation"`
	Color string `json:"color" example:"#0dce13"`
}

type siteRadarOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         struct {
		Data    []RadarFrame `json:"data" doc:"Oldest first; the last one is the newest there is"`
		Picture RadarPicture `json:"picture"`
		Scale   []RadarShade `json:"scale" doc:"The colours, from NOAA's own legend for these pictures; they run into one another between the marks"`
		Source  string       `json:"source" doc:"The credit to show with the pictures" example:"Radar: NOAA/National Weather Service"`
	}
}

type siteRadarFrameInput struct {
	LocationID int32  `path:"location_id" minimum:"1" doc:"The location"`
	File       string `path:"file" maxLength:"40" doc:"The frame's time, as in the list's url" example:"20270301T115400Z.png"`
}

type pngOutput struct {
	ContentType  string `header:"Content-Type"`
	CacheControl string `header:"Cache-Control"`
	Body         []byte
}

// radarFail turns the radar service's errors into answers. Nothing of the
// cause is passed on: the service has logged it, without the place.
func radarFail(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, radar.ErrNoCoverage):
		return fail(ctx, http.StatusNotFound, "NOAA's radar pictures do not cover this location")
	case errors.Is(err, radar.ErrNoFrame):
		return fail(ctx, http.StatusNotFound, "radar frame not found; frames are kept for about an hour, so list them again")
	case errors.Is(err, radar.ErrUnavailable):
		return fail(ctx, http.StatusServiceUnavailable, "weather radar is unavailable right now; treat it as unknown, not as no rain")
	}
	return fail(ctx, http.StatusInternalServerError, "the radar picture could not be made", err)
}

func registerSiteRadar(api huma.API, d Deps, who string) {
	off := func(ctx context.Context) error {
		return fail(ctx, http.StatusServiceUnavailable, "weather radar is not available on this server")
	}
	const what = " Precipitation as NOAA's weather radars see it (the MRMS base reflectivity mosaic of the National Weather Service), for the lower 48 states, Alaska, Hawaii, Puerto Rico and the Caribbean, and Guam. " +
		"A place outside those answers 404. 503 when NOAA cannot be reached or its newest picture is more than 30 minutes old: treat that as unknown, never as no rain. " +
		"The location is not sent to NOAA: a whole square degree or more of the map is asked for and the picture is cut out here."

	huma.Register(api, huma.Operation{
		OperationID: "list-location-radar-frames",
		Method:      http.MethodGet,
		Path:        "/locations/{location_id}/radar/frames",
		Summary:     "List the last hour's weather radar pictures around one of an account's locations",
		Description: "The times of a loop: a picture about every five minutes over the last hour, and the newest, which is usually one to four minutes old. " +
			"Each has the address of its picture, a square reaching 40 miles from the location to each side, and `picture` and `scale` say how to draw on it and read its colours." + what + who,
		Tags:     []string{tagSite},
		Security: requires(scopeReadWeather),
	}, func(ctx context.Context, in *locationPath) (*siteRadarOutput, error) {
		site, err := d.siteLocation(ctx, in.LocationID)
		if err != nil {
			return nil, err
		}
		if d.Radar == nil {
			return nil, off(ctx)
		}
		times, err := d.Radar.Frames(ctx, site.Lat, site.Lng)
		if err != nil {
			return nil, radarFail(ctx, err)
		}
		out := &siteRadarOutput{CacheControl: sitePrivateCache}
		out.Body.Data = make([]RadarFrame, 0, len(times))
		for _, t := range times {
			out.Body.Data = append(out.Body.Data, RadarFrame{Time: t.UTC(),
				URL: fmt.Sprintf("%s/locations/%d/radar/frames/%s.png", PublicPath, site.LocationID, t.UTC().Format(radarTime))})
		}
		out.Body.Picture = RadarPicture{WidthPx: radar.PictureSize, HeightPx: radar.PictureSize, MilesPerPixel: radar.MilesPerPixel,
			SiteX: radar.PictureSize / 2, SiteY: radar.PictureSize / 2}
		for _, s := range radar.Scale {
			out.Body.Scale = append(out.Body.Scale, RadarShade(s))
		}
		out.Body.Source = radar.Credit
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-location-radar-frame",
		Method:      http.MethodGet,
		Path:        "/locations/{location_id}/radar/frames/{file}",
		Summary:     "Get one weather radar picture around one of an account's locations",
		Description: "The PNG itself: 480 by 480 pixels, north up, the location in the middle, 40 miles to each side. Transparent where no precipitation was seen, which includes places no radar sees (behind mountains, far from a radar). " +
			"Use the `url` from `list-location-radar-frames`; any other time answers 404. Nothing is drawn on it: the credit in the list's `source` belongs beside it. " + imageRateNote + what + who,
		Tags:     []string{tagSite},
		Security: requires(scopeReadWeather),
		Metadata: map[string]any{metaSessionUncounted: true},
		Responses: map[string]*huma.Response{"200": {
			Description: "The picture, as a PNG",
			Content:     map[string]*huma.MediaType{"image/png": {Schema: &huma.Schema{Type: "string", Format: "binary"}}},
		}},
	}, func(ctx context.Context, in *siteRadarFrameInput) (*pngOutput, error) {
		site, err := d.siteLocation(ctx, in.LocationID)
		if err != nil {
			return nil, err
		}
		if d.Radar == nil {
			return nil, off(ctx)
		}
		stem, isPNG := strings.CutSuffix(in.File, ".png")
		at, perr := time.Parse(radarTime, stem)
		if !isPNG || perr != nil {
			return nil, radarFail(ctx, radar.ErrNoFrame)
		}
		b, err := d.Radar.Picture(ctx, site.Lat, site.Lng, at)
		if err != nil {
			return nil, radarFail(ctx, err)
		}
		return &pngOutput{ContentType: "image/png", CacheControl: radarFrameCache, Body: b}, nil
	})
}
