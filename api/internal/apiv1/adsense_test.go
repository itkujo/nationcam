package apiv1

import (
	"net/http"
	"strings"
	"testing"
)

func TestAdPlacementsMatchTheEnum(t *testing.T) {
	if got := strings.Join(AdPlacements, ","); got != adPlacementEnum {
		t.Fatalf("AdPlacements = %q, the enum tags say %q", got, adPlacementEnum)
	}
	for _, p := range []string{"", "bottom", "LEFT"} {
		if ValidAdPlacement(p) {
			t.Errorf("%q passed as a placement", p)
		}
	}
}

func TestAdSenseUnit(t *testing.T) {
	for placement, want := range map[string][]string{
		"left":   {"width:160px;height:600px"},
		"right":  {"width:160px;height:600px"},
		"top":    {`data-ad-format="horizontal"`, `data-full-width-responsive="false"`, "display:block"},
		"inline": {`data-ad-format="horizontal"`, `data-full-width-responsive="false"`},
		"mobile": {`data-ad-format="auto"`, `data-full-width-responsive="true"`},
	} {
		unit := AdSenseUnit("7258894407", placement)
		for _, w := range append(want, `data-ad-client="`+AdSenseClient+`"`, `data-ad-slot="7258894407"`, `class="adsbygoogle"`) {
			if !strings.Contains(unit, w) {
				t.Errorf("%s: %q lacks %q", placement, unit, w)
			}
		}
		// The page loads the library and asks for the ad: a second loader or
		// a second push is an error in Google's library.
		if strings.Contains(unit, "<script") {
			t.Errorf("%s: unit carries a script: %q", placement, unit)
		}
		if got := AdSenseSlotOf(unit); got != "7258894407" {
			t.Errorf("%s: AdSenseSlotOf = %q", placement, got)
		}
	}
	pasted := `<script async src="https://pagead2.googlesyndication.com/pagead/js/adsbygoogle.js?client=ca-pub-1"></script>
<ins class="adsbygoogle" style="display:block" data-ad-client="ca-pub-1" data-ad-slot="1982516992"></ins>
<script>(adsbygoogle = window.adsbygoogle || []).push({});</script>`
	if got := AdSenseSlotOf(pasted); got != "1982516992" {
		t.Errorf("pasted unit: slot %q", got)
	}
	for _, own := range []string{"", `<a href="https://x.example"><img src="https://x.example/a.png"></a>`, `<div data-ad-slot="1982516992"></div>`} {
		if got := AdSenseSlotOf(own); got != "" {
			t.Errorf("%q read as a Google ad (%q)", own, got)
		}
	}
	for s, ok := range map[string]bool{"7258894407": true, "12345": false, "72588944o7": false, "": false} {
		if ValidAdSenseSlot(s) != ok {
			t.Errorf("ValidAdSenseSlot(%q) = %v", s, !ok)
		}
	}
}

func TestGoogleAds(t *testing.T) {
	h, _, _ := contentRouter(t)

	rec := call(t, h, http.MethodPost, "/v1/staff/ads", staff(), map[string]any{
		"name": "Google top", "type": "banner_html", "placement": "top", "adsense_slot": "7258894407",
		"click_url": "https://dropped.example",
	})
	want(t, rec, 201, "create a Google ad")
	a := decode[StaffAd](t, rec.Body.Bytes())
	if a.AdSenseSlot != "7258894407" || a.Placement != "top" || a.ClickURL != "" || a.HTMLCode != AdSenseUnit("7258894407", "top") {
		t.Fatalf("created = %+v", a)
	}
	ad := "/v1/staff/ads/1"

	// Moved to a rail, its code is written again for the rail.
	rec = callRaw(t, h, http.MethodPatch, ad, staff(), `{"placement":"left"}`)
	want(t, rec, 200, "move to the left rail")
	if a = decode[StaffAd](t, rec.Body.Bytes()); a.HTMLCode != AdSenseUnit("7258894407", "left") {
		t.Fatalf("after the move: %q", a.HTMLCode)
	}
	// Another unit.
	rec = callRaw(t, h, http.MethodPatch, ad, staff(), `{"adsense_slot":"1982516992"}`)
	want(t, rec, 200, "change the unit")
	if a = decode[StaffAd](t, rec.Body.Bytes()); a.AdSenseSlot != "1982516992" || a.HTMLCode != AdSenseUnit("1982516992", "left") {
		t.Fatalf("after the new unit: %+v", a)
	}
	// Replaced by our own creative: no longer a Google ad, and a later move
	// leaves the creative alone.
	rec = callRaw(t, h, http.MethodPatch, ad, staff(), `{"html_code":"<b>ours</b>","click_url":"https://ours.example"}`)
	want(t, rec, 200, "our own creative")
	if a = decode[StaffAd](t, rec.Body.Bytes()); a.AdSenseSlot != "" || a.HTMLCode != "<b>ours</b>" || a.ClickURL != "https://ours.example" {
		t.Fatalf("our own: %+v", a)
	}
	rec = callRaw(t, h, http.MethodPatch, ad, staff(), `{"placement":"inline"}`)
	want(t, rec, 200, "move our own")
	if a = decode[StaffAd](t, rec.Body.Bytes()); a.HTMLCode != "<b>ours</b>" || a.Placement != "inline" {
		t.Fatalf("our own, moved: %+v", a)
	}

	for name, body := range map[string]map[string]any{
		"both":         {"name": "x", "type": "banner_html", "placement": "top", "adsense_slot": "7258894407", "html_code": "<b>x</b>"},
		"no placement": {"name": "x", "type": "banner_html", "adsense_slot": "7258894407"},
		"a pre-roll":   {"name": "x", "video_url": "https://a.example/v.mp4", "adsense_slot": "7258894407"},
		"not an id":    {"name": "x", "type": "banner_html", "placement": "top", "adsense_slot": "ca-pub-1"},
	} {
		want(t, call(t, h, http.MethodPost, "/v1/staff/ads", staff(), body), 422, name)
	}
}
