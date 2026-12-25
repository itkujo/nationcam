package apiv1

import (
	"fmt"
	"regexp"
	"strings"
)

// AdSenseClient is NationCam's AdSense publisher id. It must match the three
// copies on the website: ADSENSE_CLIENT and the google-adsense-account meta
// tag in web-next/src/routes/__root.tsx, and web-next/public/ads.txt.
const AdSenseClient = "ca-pub-7286243668972753"

// AdPlacements are the banner slots an ad can be sold for, in the order the
// admin form lists them. `mobile` is the horizontal slot above the footer: it
// shows at every width and keeps the name it was first stored under.
var AdPlacements = []string{"left", "right", "top", "inline", "mobile"}

// adPlacementEnum is AdPlacements for a Huma `enum` tag, which must be a
// constant. A test holds the two together.
const adPlacementEnum = "left,right,top,inline,mobile"

// ValidAdPlacement reports whether p is a banner slot.
func ValidAdPlacement(p string) bool {
	for _, v := range AdPlacements {
		if v == p {
			return true
		}
	}
	return false
}

var adSenseSlotRE = regexp.MustCompile(`^[0-9]{6,20}$`)
var adSenseSlotInHTML = regexp.MustCompile(`data-ad-slot\s*=\s*["']?([0-9]{6,20})`)

// ValidAdSenseSlot reports whether s looks like an AdSense ad unit id.
func ValidAdSenseSlot(s string) bool { return adSenseSlotRE.MatchString(s) }

// AdSenseSlotOf returns the ad unit id of a banner whose creative is an
// AdSense unit, pasted or built by AdSenseUnit, and "" for anything else.
func AdSenseSlotOf(html string) string {
	if !strings.Contains(strings.ToLower(html), "adsbygoogle") {
		return ""
	}
	m := adSenseSlotInHTML.FindStringSubmatch(html)
	if m == nil {
		return ""
	}
	return m[1]
}

// AdSenseUnit is the creative stored for a Google ad in a placement: the one
// place that decides what each slot asks Google for. It holds no script: the
// page loads the AdSense library once and BannerSlot asks for the ad.
//
//   - left, right: a fixed 160x600 skyscraper, the width of the side gutter.
//   - top, inline: a horizontal ad as wide as the column it sits in and never
//     full-bleed, so it stays a slim strip between sections.
//   - mobile (above the footer): Google picks the shape, full width on a phone.
func AdSenseUnit(slot, placement string) string {
	attrs := fmt.Sprintf(`data-ad-client="%s" data-ad-slot="%s"`, AdSenseClient, slot)
	switch placement {
	case "left", "right":
		return `<ins class="adsbygoogle" style="display:inline-block;width:160px;height:600px" ` + attrs + `></ins>`
	case "top", "inline":
		return `<ins class="adsbygoogle" style="display:block" ` + attrs +
			` data-ad-format="horizontal" data-full-width-responsive="false"></ins>`
	default:
		return `<ins class="adsbygoogle" style="display:block" ` + attrs +
			` data-ad-format="auto" data-full-width-responsive="true"></ins>`
	}
}
