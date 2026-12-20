package apiv1

import (
	"context"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/brandon-relentnet/nationcam/api/internal/archive"
	"github.com/brandon-relentnet/nationcam/api/internal/db"
	"github.com/brandon-relentnet/nationcam/api/internal/stamp"
)

// The stamped download (DAN-592): one archived frame with a strip printed
// below it saying which camera took it, when, and the weather recorded for
// that moment.
//
// Composed at read time from siteweather.Link's answer (frameConditions);
// nothing is stored per photo and the archived file is only read. Only the
// primary reading is printed. Lightning and alerts are left off: a line on
// a printed photo cannot carry the footnote that satellite lightning is not
// a safety system.

// stampCache is the stamped frame's Cache-Control: private, and short, since
// a reading filled in later can change what the strip says.
const stampCache = "private, max-age=300"

// stampLines is what the strip says for a frame taken at `at`: the camera,
// the date and time on the archive's clock with the zone, and, when a
// primary reading was recorded, its values and what it is.
func stampLines(camera string, at time.Time, primary *FrameReading) stamp.Lines {
	local := at.In(archive.Location)
	lines := stamp.Lines{camera, local.Format("Mon, Jan 2, 2006 · 3:04 PM MST")}
	if primary == nil {
		return lines
	}
	if v := stampValues(*primary); v != "" {
		lines = append(lines, v)
		lines = append(lines, stampSource(*primary))
	}
	return lines
}

func round(v float64) string { return strconv.Itoa(int(math.Round(v))) }

func trimNum(v float64) string {
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
}

var compass = []string{"N", "NE", "E", "SE", "S", "SW", "W", "NW"}

// compassPoint is a wind direction in degrees as one of eight points.
func compassPoint(deg float64) string {
	i := int(math.Round(math.Mod(math.Mod(deg, 360)+360, 360)/45)) % 8
	return compass[i]
}

// stampValues is the reading's values in words. A value the source did not
// give is not printed; a station that reports no precipitation says nothing
// about rain.
func stampValues(r FrameReading) string {
	var parts []string
	if r.TempF != nil {
		t := round(*r.TempF) + "°F"
		if r.FeelsF != nil && round(*r.FeelsF) != round(*r.TempF) {
			t += ", feels " + round(*r.FeelsF) + "°F"
		}
		parts = append(parts, t)
	}
	if r.HumidityPct != nil {
		parts = append(parts, "Humidity "+round(*r.HumidityPct)+"%")
	}
	if r.WindMph != nil {
		wind := "Wind "
		if r.WindDirDeg != nil && math.Round(*r.WindMph) > 0 {
			wind += compassPoint(*r.WindDirDeg) + " "
		}
		wind += round(*r.WindMph) + " mph"
		if r.GustMph != nil && math.Round(*r.GustMph) > math.Round(*r.WindMph) {
			wind += ", gusts " + round(*r.GustMph)
		}
		parts = append(parts, wind)
	}
	switch {
	case r.PrecipRateInHr != nil && *r.PrecipRateInHr > 0:
		parts = append(parts, "Rain "+trimNum(*r.PrecipRateInHr)+" in/hr")
	case r.PrecipIn != nil && *r.PrecipIn > 0:
		parts = append(parts, "Rain "+trimNum(*r.PrecipIn)+" in")
	case r.PrecipIn != nil:
		parts = append(parts, "No rain")
	}
	if r.VisibilityMi != nil {
		parts = append(parts, "Visibility "+trimNum(*r.VisibilityMi)+" mi")
	}
	if r.Condition != "" {
		parts = append(parts, r.Condition)
	}
	return strings.Join(parts, " · ")
}

// stampSource says what the reading is and when it is for, in the words the
// member's photo viewer uses (web-next/src/lib/frameConditions.ts): a model
// value is never called a measurement, a station reading says how far away
// the station is, and an Open-Meteo value is credited.
func stampSource(r FrameReading) string {
	when := r.ObservedAt.In(archive.Location).Format("3:04 PM MST")
	src := strings.TrimPrefix(r.Source, "backfill:")
	var line string
	switch {
	case strings.HasPrefix(src, "nws:"):
		station := strings.TrimPrefix(src, "nws:")
		if r.DistanceMi != nil {
			line = "Measured at " + station + ", " + round(*r.DistanceMi) + " mi away, " + when
		} else {
			line = "Measured at " + station + ", " + when
		}
	case strings.HasPrefix(src, "station:"):
		line = "Measured on site, " + when
	case strings.HasPrefix(src, "open-meteo"):
		line = "Model reading for " + when + " · Weather data by Open-Meteo.com"
	case r.Kind == "observed":
		line = "Measured, " + when + " · " + src
	default:
		line = "Model reading for " + when + " · " + src
	}
	if r.Backfilled {
		line = "Filled in later · " + line
	}
	return line
}

type stampedFrameInput struct {
	CameraID int32  `path:"camera_id" minimum:"1" doc:"The camera"`
	Day      string `path:"day" doc:"YYYY-MM-DD" example:"2026-12-04"`
	File     string `path:"file" doc:"The frame, HHMM.jpg" example:"1430.jpg"`
}

type catalogueStampedFrameInput struct {
	StateSlug    string `path:"state_slug" maxLength:"200" doc:"The slug of the state the camera is in" example:"louisiana"`
	LocationSlug string `path:"location_slug" maxLength:"200" doc:"The slug of the location the camera is at" example:"grand-isle"`
	CameraSlug   string `path:"camera_slug" maxLength:"200" doc:"The camera's slug" example:"beach-cam"`
	Day          string `path:"day" doc:"YYYY-MM-DD" example:"2026-12-04"`
	File         string `path:"file" doc:"The frame, HHMM.jpg" example:"1430.jpg"`
}

// publicStampCache: a public camera's stamped frame may be cached by anyone,
// briefly, since a reading filled in later can change what the strip says.
const publicStampCache = "public, max-age=300"

// stampedFrame is the stamped JPEG of one archived frame of row, the one
// composition both the member and the public operation answer with. The
// caller has already decided that its caller may have the frame.
func (d Deps) stampedFrame(ctx context.Context, row db.ListCamerasV1Row, day, file string) ([]byte, error) {
	compose := d.Stamp
	if compose == nil {
		compose = stamp.Compose
	}
	notFound := fail(ctx, http.StatusNotFound, "frame not found")
	if d.Snapshots == nil {
		return nil, notFound
	}
	// Resolve checks the day and the file against the exact shape the
	// archive writes, so nothing else reaches the filesystem.
	path, err := d.Snapshots.Resolve(archive.KeyOf(row.VideoID, row.AccountID), day, file)
	if err != nil {
		return nil, notFound
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, notFound
	}
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		f.Close()
		return nil, notFound
	}
	src, err := io.ReadAll(f)
	f.Close()
	if err != nil {
		return nil, notFound
	}
	stem := strings.TrimSuffix(file, ".jpg")
	if len(stem) != 4 {
		return nil, notFound
	}
	_, at, ok := frameOf(row.VideoID, day, stem[:2]+":"+stem[2:], file, func() (time.Time, bool) { return st.ModTime(), true })
	if !ok {
		return nil, notFound
	}
	linked, err := d.frameConditions(ctx, row, []time.Time{at})
	if err != nil {
		return nil, err
	}
	var primary *FrameReading
	if c := linked[0].conditions; c != nil {
		primary = c.Primary
	}
	out, err := compose(src, stampLines(row.Title, at, primary))
	if err != nil {
		slog.Warn("v1 archive: stamp failed", "camera_id", row.VideoID, "day", day, "file", file, "error", err)
		return nil, fail(ctx, http.StatusInternalServerError, "the frame could not be stamped")
	}
	return out, nil
}

const stampDescription = "The frame as a JPEG with a strip added below the picture (the image grows; nothing of the photo is covered): the camera's name, the date and time it was taken on the archive's clock with the zone, " +
	"and, when the weather recorder stored a reading for that place and moment, the primary reading's values and what it is " +
	"(`Model reading for 2:00 PM CDT · Weather data by Open-Meteo.com`, or `Measured at KMSY, 6 mi away, 1:53 PM CDT`). " +
	"The reading is the one `get-camera-frame-conditions` gives as `primary`; a value the source did not give is not printed, and lightning and alerts are not printed. " +
	"A frame with no recorded weather gets the strip without it. The archived photo itself is not changed. 404 for a frame the archive does not hold."

func registerStampedFrame(api huma.API, d Deps) {
	huma.Register(api, huma.Operation{
		OperationID: "get-camera-frame-stamped",
		Method:      http.MethodGet,
		Path:        "/cameras/{camera_id}/frames/{day}/{file}/stamped.jpg",
		Summary:     "Get one archived frame with its date, time and weather printed on it",
		Description: stampDescription + frozenNote,
		Tags:        []string{"Archive"},
		Security:    requires(scopeReadArchive),
		Responses:   jpegResponse("The frame with the strip, as a JPEG"),
	}, func(ctx context.Context, in *stampedFrameInput) (*jpegOutput, error) {
		row, err := oneCamera(ctx, d.Store, in.CameraID)
		if err != nil {
			return nil, err
		}
		if err := d.mediaAllowed(ctx, row); err != nil {
			return nil, err
		}
		out, err := d.stampedFrame(ctx, row, in.Day, in.File)
		if err != nil {
			return nil, err
		}
		return jpeg(out, stampCache), nil
	})

	// The same picture for a public camera, by its address (DAN-634): what
	// the public Archive page downloads. The camera is found through the
	// public lookup, so a private, pending or unknown camera is the same 404.
	op := catalogueOp("get-catalogue-camera-frame-stamped", http.MethodGet,
		"/cameras/{state_slug}/{location_slug}/{camera_slug}/frames/{day}/{file}/stamped.jpg",
		"Get one archived frame of a public camera with its date, time and weather printed on it",
		stampDescription+" A camera that is not public answers 404, as for one that does not exist.")
	op.Responses = jpegResponse("The frame with the strip, as a JPEG")
	huma.Register(api, op, func(ctx context.Context, in *catalogueStampedFrameInput) (*jpegOutput, error) {
		notFound := fail(ctx, http.StatusNotFound, "camera not found")
		at := cameraSlugPath{StateSlug: in.StateSlug, LocationSlug: in.LocationSlug, CameraSlug: in.CameraSlug}
		pub, err := d.Store.GetVideoBySlug(ctx, at.params())
		if isNotFound(err) {
			return nil, notFound
		}
		if err != nil {
			return nil, fail(ctx, http.StatusInternalServerError, "camera lookup failed", err)
		}
		id := pub.VideoID
		rows, err := d.Store.ListCamerasV1(ctx, db.ListCamerasV1Params{CameraID: &id, RowLimit: 1})
		if err != nil {
			return nil, fail(ctx, http.StatusInternalServerError, "camera lookup failed", err)
		}
		if len(rows) == 0 {
			return nil, notFound
		}
		out, err := d.stampedFrame(ctx, rows[0], in.Day, in.File)
		if err != nil {
			return nil, err
		}
		return jpeg(out, publicStampCache), nil
	})
}
