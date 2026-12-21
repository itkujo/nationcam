package apiv1

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/brandon-relentnet/nationcam/api/internal/db"
	"github.com/brandon-relentnet/nationcam/api/internal/places"
)

// The coordinates that came from Google, as staff see them (DAN-636). What is
// refreshed, and when, is internal/places/refresh.go's; this only shows it.

// GoogleCoordinates is a location whose coordinates came from Google.
type GoogleCoordinates struct {
	LocationID  int32       `json:"location_id"`
	AccountID   *int32      `json:"account_id,omitempty" doc:"The account the location belongs to; absent for one NationCam runs itself"`
	Name        string      `json:"name"`
	Coordinates Coordinates `json:"coordinates" doc:"In use as they are, however old"`
	PlaceID     string      `json:"place_id" doc:"The Google place they are read again from"`
	FetchedAt   time.Time   `json:"fetched_at" doc:"When Google last gave them"`
	AgeDays     int         `json:"age_days" doc:"Whole days since then"`
	Overdue     bool        `json:"overdue" doc:"Whether they are more than 30 days old, the longest Google allows them to be kept"`
	LastTriedAt *time.Time  `json:"last_tried_at,omitempty" doc:"The last refresh that did not work; absent when none has failed since fetched_at"`
	Problem     string      `json:"problem,omitempty" enum:"failed,gone" doc:"Why: failed, Google gave no usable answer, and it is tried again every hour; gone, Google no longer knows the place, which is asked again once a week. Someone has to set a gone location's coordinates by hand, or pick its address again"`
}

type listGoogleCoordinatesInput struct {
	All    bool   `query:"all" doc:"Every location whose coordinates came from Google, not only the ones that need attention"`
	Limit  int    `query:"limit" minimum:"1" maximum:"200" default:"50" doc:"How many to return"`
	Cursor string `query:"cursor" doc:"The next_cursor of the previous page; leave out for the first page"`
}

type listGoogleCoordinatesOutput struct {
	Body struct {
		Refreshing bool                `json:"refreshing" doc:"Whether this server refreshes them: false without GOOGLE_MAPS_KEY, and then they only get older"`
		Data       []GoogleCoordinates `json:"data"`
		NextCursor string              `json:"next_cursor,omitempty" doc:"Pass as cursor to get the next page; absent on the last page"`
	}
}

func registerGoogleCoordinates(api huma.API, d Deps) {
	huma.Register(api, staffOp("list-google-coordinates", http.MethodGet, "/staff/google-coordinates", "List locations whose Google coordinates need attention",
		"Coordinates the address lookup gave a location come from Google, which allows them to be kept for 30 days. The API reads them again after 25, a few an hour. "+
			"This lists the locations where that has not worked: coordinates more than 30 days old, and places Google no longer knows, by location id; `all=true` lists every location with Google coordinates. "+
			"Nothing is ever removed because of its age. Setting a location's coordinates by hand takes it off the list for good; coordinates that were typed in are never on it."),
		func(ctx context.Context, in *listGoogleCoordinatesInput) (*listGoogleCoordinatesOutput, error) {
			after, err := decodeCursor(ctx, in.Cursor)
			if err != nil {
				return nil, err
			}
			limit := in.Limit
			if limit == 0 {
				limit = defaultPageSize
			}
			now := d.now()
			overdue := now.Add(-places.KeepFor)
			rows, err := d.Store.ListGoogleCoordinatesV1(ctx, db.ListGoogleCoordinatesV1Params{
				Everything: in.All, Overdue: overdue, AfterID: after, RowLimit: int32(limit) + 1,
			})
			if err != nil {
				return nil, fail(ctx, http.StatusInternalServerError, "google coordinates list failed", err)
			}
			out := &listGoogleCoordinatesOutput{}
			out.Body.Refreshing = d.Places != nil
			if len(rows) > limit {
				rows = rows[:limit]
				out.Body.NextCursor = encodeCursor(rows[limit-1].SublocationID)
			}
			out.Body.Data = make([]GoogleCoordinates, len(rows))
			for i, r := range rows {
				g := GoogleCoordinates{
					LocationID: r.SublocationID, AccountID: r.AccountID, Name: r.Name,
					Coordinates: Coordinates{Lat: r.Lat.Float64, Lng: r.Lng.Float64},
					PlaceID:     r.GooglePlaceID, FetchedAt: r.GoogleFetchedAt.UTC(),
					AgeDays: int(now.Sub(r.GoogleFetchedAt) / (24 * time.Hour)), Overdue: r.GoogleFetchedAt.Before(overdue),
					Problem: r.GoogleRefreshError,
				}
				if r.GoogleTriedAt.Valid {
					g.LastTriedAt = utcTime(&r.GoogleTriedAt.Time)
				}
				out.Body.Data[i] = g
			}
			return out, nil
		})
}
