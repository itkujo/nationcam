package handler

import (
	"strings"

	"github.com/brandon-relentnet/nationcam/api/internal/camstream"
)

// memfsHLS is the pattern TestMemfsHLS was written against, answered by
// the one function that decides it now (DAN-642).
var memfsHLS streamOfPattern

type streamOfPattern struct{}

func (streamOfPattern) FindStringSubmatch(src string) []string {
	s := camstream.StreamOf(camstream.Camera{Src: src})
	if s.Engine != camstream.Restreamer {
		return nil
	}
	return []string{s.HLS, strings.TrimSuffix(s.Still, ".jpg")}
}
