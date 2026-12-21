-- Coordinates that came from Google and must be read from it again within 30
-- days (DAN-636). The rules are internal/places/refresh.go's.

-- ListGoogleCoordinatesDue is what a refresh pass may work on: fetched at or
-- before due, never tried first, then the ones tried longest ago, so one that
-- keeps failing never keeps another from its turn. A place ID Google said is
-- gone is only asked about again once the last time was before retry_gone.
-- name: ListGoogleCoordinatesDue :many
SELECT sublocation_id, google_place_id::text AS google_place_id, google_fetched_at::timestamptz AS google_fetched_at, lat, lng
FROM sublocations
WHERE google_place_id IS NOT NULL AND google_fetched_at <= sqlc.arg(due)::timestamptz
  AND (google_refresh_error IS DISTINCT FROM 'gone' OR google_tried_at <= sqlc.arg(retry_gone)::timestamptz)
ORDER BY google_tried_at NULLS FIRST, google_fetched_at, sublocation_id
LIMIT sqlc.arg(row_limit)::int;

-- RefreshGoogleCoordinates writes a refresh back, unless the location's
-- coordinates were changed since it was listed: then it matches nothing.
-- name: RefreshGoogleCoordinates :execrows
UPDATE sublocations
SET lat = sqlc.arg(lat)::float8, lng = sqlc.arg(lng)::float8,
    google_place_id = sqlc.arg(new_place_id)::text, google_fetched_at = sqlc.arg(fetched_at)::timestamptz,
    google_tried_at = NULL, google_refresh_error = NULL
WHERE sublocation_id = sqlc.arg(sublocation_id)
  AND google_place_id = sqlc.arg(place_id)::text AND google_fetched_at = sqlc.arg(was_fetched_at)::timestamptz;

-- MarkGoogleRefreshFailed records a refresh that did not work. The
-- coordinates and the place ID stay as they are.
-- name: MarkGoogleRefreshFailed :execrows
UPDATE sublocations
SET google_tried_at = sqlc.arg(tried_at)::timestamptz, google_refresh_error = sqlc.arg(problem)::text
WHERE sublocation_id = sqlc.arg(sublocation_id)
  AND google_place_id = sqlc.arg(place_id)::text AND google_fetched_at = sqlc.arg(was_fetched_at)::timestamptz;

-- ListGoogleCoordinatesV1 is what staff see: the locations whose Google
-- coordinates were fetched before overdue or whose place ID is gone, or with
-- everything every location with Google coordinates.
-- name: ListGoogleCoordinatesV1 :many
SELECT sublocation_id, account_id, name, lat, lng,
       google_place_id::text AS google_place_id, google_fetched_at::timestamptz AS google_fetched_at,
       google_tried_at, COALESCE(google_refresh_error, '')::text AS google_refresh_error
FROM sublocations
WHERE google_place_id IS NOT NULL AND google_fetched_at IS NOT NULL
  AND (sqlc.arg(everything)::bool OR google_fetched_at < sqlc.arg(overdue)::timestamptz OR google_refresh_error = 'gone')
  AND sublocation_id > sqlc.arg(after_id)::int
ORDER BY sublocation_id
LIMIT sqlc.arg(row_limit)::int;
