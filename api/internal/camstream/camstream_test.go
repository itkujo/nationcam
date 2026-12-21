package camstream

import "testing"

func TestStreamOf(t *testing.T) {
	const (
		ours    = "https://streamer.example/memfs/abc-123.m3u8"
		still   = "https://streamer.example/memfs/abc-123.jpg"
		outside = "https://dot.example/live/cam.m3u8"
		jpeg    = "https://dot.example/cam.jpg"
	)
	for _, tc := range []struct {
		name    string
		in      Camera
		want    Stream
		proxied bool
	}{
		{"made by the API", Camera{Src: ours, StreamID: "abc-123"},
			Stream{Engine: Restreamer, HLS: ours, Still: still, Process: "abc-123"}, true},
		{"added by staff by its address: on our server, no process we know (DAN-639)", Camera{Src: ours},
			Stream{Engine: Restreamer, HLS: ours, Still: still}, true},
		{"on our server, its own still source is ignored", Camera{Src: ours, StillSrc: jpeg},
			Stream{Engine: Restreamer, HLS: ours, Still: still}, true},
		{"a query stays on the manifest and off the still", Camera{Src: ours + "?session=1"},
			Stream{Engine: Restreamer, HLS: ours + "?session=1", Still: still}, true},
		{"plain http and a path before memfs", Camera{Src: "http://10.0.0.1:8080/x/memfs/a.m3u8"},
			Stream{Engine: Restreamer, HLS: "http://10.0.0.1:8080/x/memfs/a.m3u8", Still: "http://10.0.0.1:8080/x/memfs/a.jpg"}, true},
		{"outside, no still", Camera{Src: outside}, Stream{Engine: Outside}, false},
		{"outside, with a still source", Camera{Src: outside, StillSrc: jpeg}, Stream{Engine: Outside, Still: jpeg}, false},
		{"moved to an outside address: its process is still there to stop", Camera{Src: outside, StreamID: "abc-123"},
			Stream{Engine: Outside, Process: "abc-123"}, false},
		{"memfs only in the query", Camera{Src: "https://x.example/a?u=/memfs/a.m3u8"}, Stream{Engine: Outside}, false},
		{"a folder below memfs", Camera{Src: "https://x.example/memfs/a/b.m3u8"}, Stream{Engine: Outside}, false},
		{"not HLS", Camera{Src: "https://x.example/memfs/a.mp4"}, Stream{Engine: Outside}, false},
		{"already the proxy's address", Camera{Src: "/api/hls/7/index.m3u8"}, Stream{Engine: Outside}, false},
		{"nothing", Camera{}, Stream{Engine: Outside}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := StreamOf(tc.in)
			if got != tc.want || got.Proxied() != tc.proxied {
				t.Errorf("StreamOf(%+v) = %+v (proxied %v), want %+v (%v)", tc.in, got, got.Proxied(), tc.want, tc.proxied)
			}
		})
	}
}
