package places

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// The two Google hosts this package talks to, and nothing else.
const (
	googlePlaces  = "https://places.googleapis.com"
	googleGeocode = "https://maps.googleapis.com"

	googleTimeout = 6 * time.Second
	googleMaxBody = 1 << 20
	// googleRegion biases results to where NationCam's cameras are.
	googleRegion = "us"
)

// Google implements Provider on the Places API (New) and the Geocoding API.
// The key needs both enabled.
type Google struct {
	key string
	// Always the constants above outside this package's tests: there is no way
	// to set them from configuration.
	places, geocode string
	hc              *http.Client
}

// NewGoogle returns the provider. The key is only ever sent to Google.
func NewGoogle(key string) *Google {
	return &Google{
		key: key, places: googlePlaces, geocode: googleGeocode,
		// Its own client. A redirect is never followed, so the key goes to
		// Google's hosts only.
		hc: &http.Client{
			Timeout:       googleTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// GoogleError is Google refusing a request. It carries Google's status words
// and never its message, which can quote what was sent.
type GoogleError struct {
	HTTP   int
	Status string // "PERMISSION_DENIED", "REQUEST_DENIED", …
	Reason string // "API_KEY_INVALID", …
}

func (e *GoogleError) Error() string {
	msg := "google: HTTP " + strconv.Itoa(e.HTTP)
	if e.Status != "" {
		msg += " " + e.Status
	}
	if e.Reason != "" {
		msg += " " + e.Reason
	}
	return msg
}

var statusWord = regexp.MustCompile(`^[A-Z0-9_]{1,60}$`)

// word keeps a status only when it is one: an error made of it can be logged.
func word(s string) string {
	if statusWord.MatchString(s) {
		return s
	}
	return ""
}

func (g *Google) Suggest(ctx context.Context, text, session string) ([]Suggestion, error) {
	body, err := json.Marshal(map[string]string{"input": text, "regionCode": googleRegion, "sessionToken": session})
	if err != nil {
		return nil, err
	}
	var out struct {
		Suggestions []struct {
			Place *struct {
				ID   string `json:"placeId"`
				Text struct {
					Text string `json:"text"`
				} `json:"text"`
			} `json:"placePrediction"`
		} `json:"suggestions"`
	}
	if err := g.callPlaces(ctx, http.MethodPost, "/v1/places:autocomplete", body,
		"suggestions.placePrediction.placeId,suggestions.placePrediction.text.text", &out); err != nil {
		return nil, err
	}
	found := []Suggestion{}
	for _, s := range out.Suggestions {
		if s.Place != nil && s.Place.ID != "" && s.Place.Text.Text != "" {
			found = append(found, Suggestion{ID: s.Place.ID, Text: s.Place.Text.Text})
		}
	}
	return found, nil
}

func (g *Google) Resolve(ctx context.Context, id, session string) (Place, error) {
	p, err := g.details(ctx, id, "?"+url.Values{"sessionToken": {session}}.Encode(), "id,formattedAddress,location")
	if errors.Is(err, errNoPosition) {
		return Place{}, ErrNotFound
	}
	return p, err
}

// Position asks for the id and the location alone. The location makes it a
// Place Details Essentials call, the cheapest that gives coordinates; the id
// adds nothing to the price, and is how Google says a place ID was replaced.
// movedPlaceId is deliberately not read: it is where a business has moved to,
// and a camera does not move with it.
func (g *Google) Position(ctx context.Context, id string) (Place, error) {
	return g.details(ctx, id, "", "id,location")
}

// errNoPosition is a place Google knows but gives no location for.
var errNoPosition = errors.New("google: the place has no location")

// details is one Place Details (New) call. An id Google does not know is
// ErrNotFound: an obsolete one answers NOT_FOUND, a malformed one 400.
func (g *Google) details(ctx context.Context, id, query, fields string) (Place, error) {
	var out struct {
		ID       string `json:"id"`
		Address  string `json:"formattedAddress"`
		Location *struct {
			Lat float64 `json:"latitude"`
			Lng float64 `json:"longitude"`
		} `json:"location"`
	}
	err := g.callPlaces(ctx, http.MethodGet, "/v1/places/"+url.PathEscape(id)+query, nil, fields, &out)
	var refused *GoogleError
	if errors.As(err, &refused) && refused.Reason == "" &&
		((refused.HTTP == http.StatusNotFound && refused.Status == "NOT_FOUND") ||
			(refused.HTTP == http.StatusBadRequest && refused.Status == "INVALID_ARGUMENT")) {
		return Place{}, ErrNotFound // a bad key also answers 400, with a reason
	}
	if err != nil {
		return Place{}, err
	}
	if out.Location == nil {
		return Place{}, errNoPosition
	}
	return Place{ID: cmp.Or(out.ID, id), Address: out.Address, Lat: out.Location.Lat, Lng: out.Location.Lng}, nil
}

func (g *Google) AddressAt(ctx context.Context, lat, lng float64) (string, error) {
	at := strconv.FormatFloat(lat, 'f', -1, 64) + "," + strconv.FormatFloat(lng, 'f', -1, 64)
	results, err := g.geocoded(ctx, url.Values{"latlng": {at}})
	if err != nil {
		return "", err
	}
	for _, r := range results {
		// Where nothing has an address Google gives a "plus code" and then
		// the county: neither is an address.
		if r.Address != "" && !slices.Contains(r.Types, "plus_code") && !r.coarse() && !slices.Contains(r.Types, "administrative_area_level_2") {
			return r.Address, nil
		}
	}
	return "", ErrNotFound
}

func (g *Google) Locate(ctx context.Context, address string) (Place, error) {
	results, err := g.geocoded(ctx, url.Values{"address": {address}, "region": {googleRegion}})
	if err != nil {
		return Place{}, err
	}
	if len(results) == 0 || results[0].Partial || results[0].coarse() || results[0].Geometry.Location == nil {
		return Place{}, ErrNotFound
	}
	r := results[0]
	return Place{ID: r.ID, Address: r.Address, Lat: r.Geometry.Location.Lat, Lng: r.Geometry.Location.Lng}, nil
}

type geocodeResult struct {
	ID       string   `json:"place_id"` // the same ids the Places API uses
	Address  string   `json:"formatted_address"`
	Types    []string `json:"types"`
	Partial  bool     `json:"partial_match"`
	Geometry struct {
		Location *struct {
			Lat float64 `json:"lat"`
			Lng float64 `json:"lng"`
		} `json:"location"`
	} `json:"geometry"`
}

// coarse reports a result no smaller than a state.
func (r geocodeResult) coarse() bool {
	return slices.Contains(r.Types, "country") || slices.Contains(r.Types, "administrative_area_level_1")
}

func (g *Google) geocoded(ctx context.Context, q url.Values) ([]geocodeResult, error) {
	q.Set("key", g.key) // this API takes the key only in the address: see send
	var out struct {
		Status  string          `json:"status"`
		Results []geocodeResult `json:"results"`
	}
	code, body, err := g.send(ctx, http.MethodGet, g.geocode+"/maps/api/geocode/json?"+q.Encode(), nil, nil)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(body, &out); err != nil && code == http.StatusOK {
		return nil, errors.New("google: the answer is not JSON")
	}
	if code == http.StatusOK && out.Status == "ZERO_RESULTS" {
		return nil, nil
	}
	if code != http.StatusOK || out.Status != "OK" {
		return nil, &GoogleError{HTTP: code, Status: word(out.Status)}
	}
	return out.Results, nil
}

// callPlaces makes one Places API call. fields is the field mask: only what is
// named is answered, and billed.
func (g *Google) callPlaces(ctx context.Context, method, path string, body []byte, fields string, out any) error {
	code, answer, err := g.send(ctx, method, g.places+path, body, map[string]string{
		"X-Goog-Api-Key": g.key, "X-Goog-FieldMask": fields,
	})
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		var e struct {
			Error struct {
				Status  string `json:"status"`
				Details []struct {
					Reason string `json:"reason"`
				} `json:"details"`
			} `json:"error"`
		}
		_ = json.Unmarshal(answer, &e) // an unreadable refusal is still a refusal
		refused := &GoogleError{HTTP: code, Status: word(e.Error.Status)}
		for _, d := range e.Error.Details {
			if refused.Reason == "" {
				refused.Reason = word(d.Reason)
			}
		}
		return refused
	}
	if err := json.Unmarshal(answer, out); err != nil {
		return errors.New("google: the answer is not JSON")
	}
	return nil
}

// send makes one request and reads the answer. No error it returns carries
// the address asked for, which can hold the key and what a person typed.
func (g *Google) send(ctx context.Context, method, target string, body []byte, headers map[string]string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return 0, nil, errors.New("google: the request could not be made")
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := g.hc.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the *url.Error itself prints the address
		}
		return 0, nil, fmt.Errorf("google: %w", err)
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(res.Body, googleMaxBody))
	if err != nil {
		return 0, nil, fmt.Errorf("google: reading the answer: %w", err)
	}
	return res.StatusCode, answer, nil
}

var (
	_ Provider = (*Google)(nil)
	_ Provider = (*Fake)(nil)
)
