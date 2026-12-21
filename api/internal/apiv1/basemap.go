package apiv1

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/brandon-relentnet/nationcam/api/internal/basemap"
)

// The ground a map is drawn on (DAN-646): NationCam's own copy of
// OpenStreetMap as vector tiles, its letters and its style. Catalogue
// operations: public data, the same for everyone, any credential. A browser
// reads them through the website's own address (/_site), so a page with a map
// asks nobody else where someone is looking.

const (
	// A tile's address names the version of the data, so it never changes.
	mapTileCache = "public, max-age=2592000, immutable"
	// An address of another version than the one served (a page left open over
	// an update): answered with what there is, and asked for again soon.
	mapOldTileCache = "public, max-age=300"
	mapGlyphCache   = "public, max-age=2592000"
	mapStyleCache   = "public, max-age=3600"

	mvtType = "application/vnd.mapbox-vector-tile"
	pbfType = "application/x-protobuf"
)

type mapFileOutput struct {
	ContentType  string `header:"Content-Type"`
	CacheControl string `header:"Cache-Control"`
	Body         []byte
}

type mapTileInput struct {
	Build string `path:"build" pattern:"^[0-9a-f]{8}$" maxLength:"8" doc:"The version of the map data, from the style" example:"1f0c9a2e"`
	Z     int    `path:"z" minimum:"0" maximum:"24"`
	X     int    `path:"x" minimum:"0"`
	Y     int    `path:"y" minimum:"0"`
}

type mapGlyphInput struct {
	Font  string `path:"font" maxLength:"40" doc:"A font the style names" example:"noto-sans-regular"`
	Range string `path:"range" pattern:"^[0-9]{1,5}-[0-9]{1,5}$" maxLength:"11" doc:"256 letters by code point" example:"0-255"`
}

func registerBasemap(api huma.API, d Deps) {
	ready := func(ctx context.Context) error {
		if d.Basemap == nil {
			return fail(ctx, http.StatusServiceUnavailable, "the map is not available on this server")
		}
		return nil
	}
	file := func(what, contentType string) map[string]*huma.Response {
		return map[string]*huma.Response{"200": {
			Description: what,
			Content:     map[string]*huma.MediaType{contentType: {Schema: &huma.Schema{Type: "string", Format: "binary"}}},
		}}
	}
	const credit = " Map data © OpenStreetMap contributors, under the Open Database License: a map made with it must show that credit, linked to https://www.openstreetmap.org/copyright (it is the `attribution` in the style). 503 when this server has no map data."

	style := catalogueOp("get-map-style", http.MethodGet, "/map/style",
		"Get the style of NationCam's base map",
		"A MapLibre style document (version 8): a dark, quiet map of water, land, roads, borders and place names in the United States and its territories. "+
			"Its tile and glyph addresses are relative to this operation's own address; a renderer that needs absolute ones has to resolve them against it. "+
			"`metadata[\"nationcam:overlay-before\"]` names the layer to put weather under."+credit)
	style.Responses = file("The style, as JSON", "application/json")
	style.Metadata = map[string]any{metaMapRate: true}
	huma.Register(api, style, func(ctx context.Context, _ *struct{}) (*mapFileOutput, error) {
		if err := ready(ctx); err != nil {
			return nil, err
		}
		return &mapFileOutput{ContentType: "application/json", CacheControl: mapStyleCache, Body: d.Basemap.Style()}, nil
	})

	tile := catalogueOp("get-map-tile", http.MethodGet, "/map/tiles/{build}/{z}/{x}/{y}",
		"Get one tile of NationCam's base map",
		"A Mapbox Vector Tile (protobuf) in the Web Mercator grid, with the Protomaps basemap layers. Use the address from `get-map-style`. 404 where there is no data. "+
			"Map operations have an allowance of their own, 3000 requests a minute, apart from the credential's other requests."+credit)
	tile.Responses = file("The tile", mvtType)
	tile.Metadata = map[string]any{metaMapRate: true}
	huma.Register(api, tile, func(ctx context.Context, in *mapTileInput) (*mapFileOutput, error) {
		if err := ready(ctx); err != nil {
			return nil, err
		}
		b, err := d.Basemap.Tile(in.Z, in.X, in.Y)
		if errors.Is(err, basemap.ErrNoTile) {
			return nil, fail(ctx, http.StatusNotFound, "there is no map data here")
		}
		if err != nil {
			return nil, fail(ctx, http.StatusInternalServerError, "the map tile could not be read", err)
		}
		out := &mapFileOutput{ContentType: mvtType, CacheControl: mapTileCache, Body: b}
		if in.Build != d.Basemap.Build() {
			out.CacheControl = mapOldTileCache
		}
		return out, nil
	})

	glyphs := catalogueOp("get-map-glyphs", http.MethodGet, "/map/glyphs/{font}/{range}",
		"Get letters for the labels of NationCam's base map",
		"256 letters of a font as a MapLibre glyph file (protobuf). Empty for a range the map has no letters for. The fonts are Noto Sans, under the SIL Open Font License.")
	glyphs.Responses = file("The glyph file", pbfType)
	glyphs.Metadata = map[string]any{metaMapRate: true}
	huma.Register(api, glyphs, func(ctx context.Context, in *mapGlyphInput) (*mapFileOutput, error) {
		b, err := basemap.Glyphs(in.Font, in.Range)
		if err != nil {
			return nil, fail(ctx, http.StatusNotFound, "no such font or range")
		}
		return &mapFileOutput{ContentType: pbfType, CacheControl: mapGlyphCache, Body: b}, nil
	})
}
