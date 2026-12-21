// Package camstream says where a camera streams (DAN-642). StreamOf is the one
// place that decides it: nothing else in the API looks at a camera's src or
// stream_id to work out which server holds it, whether it plays through the
// signed proxy, where its still is, or whether there is a process to command.
package camstream

import "regexp"

// Engine is what holds a camera's stream.
type Engine string

const (
	// Outside is a stream on somebody else's server (a state DOT's HLS, an
	// MP4). Browsers play it from its own address, never through our proxy.
	Outside Engine = "outside"
	// Restreamer is NationCam's streaming server of today.
	Restreamer Engine = "restreamer"
)

// Camera is what StreamOf reads of a videos row.
type Camera struct {
	Src      string // videos.src
	StillSrc string // videos.still_src
	StreamID string // videos.stream_id, "" for NULL
}

// Stream is where a camera's video, still and process are.
type Stream struct {
	Engine Engine
	// HLS is the manifest the signed proxy reads, as stored; "" when the
	// camera is not on our server and is played from its own address.
	HLS string
	// Still is the address of the camera's latest JPEG; "" when it has none.
	// On our server it is the one beside the stream, and a still source of
	// the camera's own is ignored; otherwise it is that still source.
	Still string
	// Process is the engine's id of the process that reads the camera, for
	// asking its state, stopping, starting and deleting it; "" when the API
	// did not make one. It is apart from Engine on purpose: a camera staff
	// added by its address plays from our server and has no process we know
	// (DAN-639: its state is "unknown", not "offline"), and a camera whose
	// address staff changed to an outside one keeps the process it had.
	Process string
}

// Proxied reports whether the camera plays through the signed HLS proxy.
func (s Stream) Proxied() bool { return s.Engine != Outside }

// restreamerHLS matches a manifest on Restreamer; its still sits beside it as
// .jpg. Same rule as streamPoster in web-next/src/lib/seo.ts.
var restreamerHLS = regexp.MustCompile(`^(https?://[^?]+/memfs/[^/?]+)\.m3u8`)

// StreamOf says where a camera streams.
func StreamOf(c Camera) Stream {
	if m := restreamerHLS.FindStringSubmatch(c.Src); m != nil {
		return Stream{Engine: Restreamer, HLS: c.Src, Still: m[1] + ".jpg", Process: c.StreamID}
	}
	return Stream{Engine: Outside, Still: c.StillSrc, Process: c.StreamID}
}
