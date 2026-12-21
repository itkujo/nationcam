package radar

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// noaaHost is the NWS's public map server (OGC WMS), the only address this
// package talks to. The service states no fees and no access constraints, and
// NWS information is in the public domain, for any lawful purpose, as long as
// it is not claimed as one's own, nor altered and then shown as official
// (https://www.weather.gov/disclaimer). The same page asks for sensible
// request rates and, when a service is down, no more than one try a minute.
const noaaHost = "https://opengeo.ncep.noaa.gov"

const (
	noaaTimeout = 5 * time.Second
	// A cell is 100 KB in heavy weather; the list of times about 8 KB.
	noaaMaxBody = 2 << 20
	noaaAgent   = "NationCam weather radar (nationcam.com)"
	noaaTime    = "2006-01-02T15:04:05.000Z"
	retryPause  = time.Second
)

// NOAA implements Source on the quality-controlled base reflectivity layers
// ({region}_bref_qcd).
type NOAA struct {
	base  string // noaaHost outside this package's tests: no setting reaches it
	pause time.Duration
	hc    *http.Client
}

func NewNOAA() *NOAA {
	return &NOAA{base: noaaHost, pause: retryPause, hc: &http.Client{
		Timeout: noaaTimeout,
		// A redirect is never followed.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (n *NOAA) url(region string, q url.Values) string {
	q.Set("service", "WMS")
	q.Set("version", "1.3.0")
	return fmt.Sprintf("%s/geoserver/%s/%s_bref_qcd/ows?%s", n.base, region, region, q.Encode())
}

func (n *NOAA) Times(ctx context.Context, region string) ([]time.Time, error) {
	body, err := n.get(ctx, n.url(region, url.Values{"request": {"GetCapabilities"}}), "text/xml")
	if err != nil {
		return nil, err
	}
	times, err := parseTimes(body)
	if err != nil {
		return nil, &UpstreamError{Reason: "bad response"}
	}
	return times, nil
}

// parseTimes reads the layer's time dimension: every time there is a picture
// for, written out one by one.
func parseTimes(body []byte) ([]time.Time, error) {
	dec := xml.NewDecoder(strings.NewReader(string(body)))
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, errors.New("no time dimension")
		}
		el, ok := tok.(xml.StartElement)
		if !ok || el.Name.Local != "Dimension" ||
			!slices.ContainsFunc(el.Attr, func(a xml.Attr) bool { return a.Name.Local == "name" && a.Value == "time" }) {
			continue
		}
		var list string
		if err := dec.DecodeElement(&list, &el); err != nil {
			return nil, err
		}
		var out []time.Time
		for s := range strings.SplitSeq(list, ",") {
			t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
			if err != nil {
				return nil, err
			}
			out = append(out, t.UTC())
		}
		slices.SortFunc(out, time.Time.Compare)
		return slices.CompactFunc(out, time.Time.Equal), nil
	}
}

func (n *NOAA) Frame(ctx context.Context, cell Cell, at time.Time) ([]byte, error) {
	w, h := cell.Size()
	b := cell.Box
	return n.get(ctx, n.url(cell.Region, url.Values{
		"request": {"GetMap"}, "layers": {cell.Region + "_bref_qcd"}, "styles": {""},
		// EPSG:4326 is latitude first in WMS 1.3.0.
		"crs": {"EPSG:4326"}, "bbox": {fmt.Sprintf("%d,%d,%d,%d", b.South, b.West, b.North, b.East)},
		"width": {strconv.Itoa(w)}, "height": {strconv.Itoa(h)},
		"format": {"image/png"}, "transparent": {"true"},
		"time": {at.UTC().Format(noaaTime)},
	}), "image/png")
}

// get is one read, tried once more after a 5xx. A 429 is never tried again.
func (n *NOAA) get(ctx context.Context, addr, wantType string) ([]byte, error) {
	body, again, err := n.once(ctx, addr, wantType)
	if !again {
		return body, err
	}
	select {
	case <-ctx.Done():
		return nil, err
	case <-time.After(n.pause):
	}
	body, _, err = n.once(ctx, addr, wantType)
	return body, err
}

func (n *NOAA) once(ctx context.Context, addr, wantType string) (body []byte, again bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return nil, false, &UpstreamError{Reason: "bad request"}
	}
	req.Header.Set("User-Agent", noaaAgent)
	resp, err := n.hc.Do(req)
	if err != nil { // the error itself quotes the address: it goes no further
		return nil, false, transportError(err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		wait, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return nil, false, &UpstreamError{Reason: "rate limited", RetryAfter: time.Duration(max(wait, 0)) * time.Second}
	case resp.StatusCode >= 500:
		return nil, true, &UpstreamError{Reason: "upstream 5xx"}
	case resp.StatusCode != http.StatusOK:
		return nil, false, &UpstreamError{Reason: "upstream error"}
	}
	// A WMS reports a problem as an XML document with status 200.
	if ct, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); ct != wantType {
		return nil, false, &UpstreamError{Reason: "bad response"}
	}
	body, err = io.ReadAll(io.LimitReader(resp.Body, noaaMaxBody+1))
	if err != nil {
		return nil, false, transportError(err)
	}
	if len(body) > noaaMaxBody {
		return nil, false, &UpstreamError{Reason: "bad response"}
	}
	return body, false, nil
}

func transportError(err error) error {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return &UpstreamError{Reason: "timeout"}
	}
	return &UpstreamError{Reason: "unreachable"}
}
