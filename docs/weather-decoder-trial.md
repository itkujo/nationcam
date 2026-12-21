# NOAA decoder trial: radar, wind and waves through wgrib2

DAN-649, run on 2026-12-21. The question: can one decoder read every NOAA file
the weather map needs (radar today, wind and swell in DAN-648)? **Yes.** NOAA's
own `wgrib2` 3.8.0, built into a 190 MB container, read all of them, and its
wind directions are right.

It is a trial, wired to nothing: `weather/trial/` holds a `Dockerfile`, one
script and the recorded numbers (`results-2026-12-21.json`). It ran in GitHub
Actions (`.github/workflows/weather-decoder-trial.yml`, a 4-CPU runner), because
Docker does not start on the dev machine. To run it again: start that workflow by
hand, or

```bash
docker build -t decoder-trial weather/trial
mkdir -m 777 out && docker run --rm -v "$PWD/out:/out" decoder-trial
```

It always reads the newest files, so the figures move with the weather.

## What each file is

| Product | Packing (GRIB2 template) | Grid in the file | Fetched | Decode | Peak memory |
| --- | --- | --- | --- | --- | --- |
| HRRR 10 m wind U and V | simple (5.0) | Lambert, 1799 x 1059, 3 km | 2.38 MB each | 0.03 s with gust | 26 MB |
| HRRR gust | complex, spatial differencing (5.3) | same | 1.34 MB | | |
| GFS 10 m wind and gust | complex, spatial differencing (5.3) | lat/lon 0.25°, 1440 x 721 | 2.52 MB for the three | 0.02 s | 16 MB |
| GFS-Wave, six fields, `global.0p25` | JPEG 2000 (5.40) | lat/lon 0.25°, 1440 x 721 | 3.92 MB | 0.59 s | 26 MB |
| GFS-Wave, six fields, `global.0p16` | JPEG 2000 (5.40) | lat/lon 1/6°, 2160 x 406 | 3.40 MB | 0.52 s | 23 MB |
| MRMS radar, lower 48 | PNG (5.41) | lat/lon 0.01°, 7000 x 3500 | 1.74 MB, whole file, gzipped | 0.32 s | 149 MB |
| MRMS radar, Alaska / Hawaii / Caribbean / Guam | PNG (5.41) | 0.01° / 0.005° / 0.01° / 0.005° | 87 / 63 / 14 / 24 KB | 0.05 to 0.14 s | 27 to 70 MB |

The gust figure comes from the file read as three messages together. The six wave
fields are `HTSGW`, `PERPW`, `DIRPW` and `SWELL`, `SWPER`, `SWDIR` "1 in
sequence". Wind and waves are cut out of files of 140 to 540 MB (wind) and 11 to
12 MB (waves) by byte range, using the `.idx` text file beside each one. Radar has
no index: one small file per scan, fetched whole.

So four packings are in use. A decoder without JPEG 2000 cannot read the waves,
and one without PNG cannot read the radar.

## How long after its time a file is there

Read from the buckets: 24 HRRR runs, 12 GFS runs, 120 radar scans. For the models
this is when the `.idx` was stored, which happens after its file.

| Product | Median | Range |
| --- | --- | --- |
| Radar scan | 1.2 min, a new one every 2 min | 0.9 to 1.9 |
| HRRR hour 0 | 51 min after the run | 50 to 60 |
| HRRR 1 hour ahead | 54 min | 53 to 64 |
| HRRR 2 hours ahead | 55 min | 54 to 71 |
| HRRR 18 hours ahead | 85 min | 73 to 142 |
| GFS wind, 6 hours ahead | 3 h 35 min | 3 h 31 to 4 h 03 |
| GFS waves, 6 hours ahead | 3 h 31 min | 3 h 30 to 3 h 34 |
| GFS wind, 120 hours ahead | 4 h 04 min | 4 h 02 to 4 h 06 |

HRRR's 1-hour-ahead field is there about 6 minutes **before** the hour it is for.
Show that one as "now", not the hour-0 field, which is nearly an hour old on
arrival.

## Are the wind directions right?

HRRR's U and V point along its own grid, not to true east and north. The file says
so (`winds(grid)`), GFS and the waves do not need it (`winds(N/S)`). Left alone,
the error grows with the distance from longitude 97.5° W: about 16° on the East
Coast and 13° on the West Coast. `-new_grid_winds earth` turns them. Three checks,
for 2026-12-21 07:00 UTC:

**1. Our own sums.** The script works out the Lambert grid and the turn itself. At
27,857 points it and wgrib2 differ by 0.024 m/s on average and 0.044 at most,
which is the rounding of the file wgrib2 writes. Along the edge, 38 points had a
value in only one of the two.

**2. GFS at the same points and time** (run 00 UTC, 7 hours ahead), wherever both
models have more than 5 m/s. The middle columns are the average of HRRR minus GFS:

| Longitude | Expected error if not turned | Not turned | Turned |
| --- | --- | --- | --- |
| 125 to 113 W | +13.4° | +11.3° | -2.6° |
| 113 to 103 W | +6.5° | +6.6° | 0.0° |
| 103 to 92 W | 0° | +4.3° | +4.3° |
| 92 to 80 W | -7.2° | -6.8° | +0.3° |
| 80 to 65 W | -15.6° | -15.4° | 0.0° |

Over all 8,882 points the average is -0.4°, the typical difference 8.6° (15.0° if
not turned), and speeds differ by 0.1 m/s on average.

**3. Airports.** 21 airports reported 8 knots or more within 15 minutes of the hour:

| | Average error | Typical size |
| --- | --- | --- |
| HRRR turned, all 21 | -0.1° | 9.9° |
| HRRR not turned, all 21 | +1.1° | 15.9° |
| East of 87 W (7), turned / not turned | -1.0° / -13.3° | 7.4° / 13.8° |
| West of 108 W (8), turned / not turned | +2.9° / +16.5° | 12.4° / 21.2° |

"All 21, not turned" looks harmless only because east and west cancel: **never
test this with one nationwide average.** Airports report direction in steps of
10°. HRRR was 2.9 knots slower than the airports on average, for a sample chosen
because the airports were windy.

## Which way a wave direction points

NOAA's parameter table gives "degree true" and no convention. Checked two ways:
the files say where waves come **from**.

- Where the wind is over 12 m/s, the direction of the waves it is raising
  (`WVDIR`) is within 1° on average of where that wind comes from (72,377 points).
- 17 NDBC buoys, which state "from": the model's `DIRPW` differs by -1.7° on
  average, 16.5° typically. Wave height is 0.3 m lower on average.

A swell layer that moves crests along must therefore add 180°.

## Which wave grid covers which US waters

Value of `HTSGW` nearest to a point in open water, in metres:

| Waters | `global.0p25` | `global.0p16` | Regional file |
| --- | --- | --- | --- |
| East Coast, Gulf, Puerto Rico | yes | yes | `atlocn.0p16` |
| West Coast | yes | yes | `wcoast.0p16` |
| Hawaii, Guam | yes | yes | `epacif.0p16` |
| American Samoa | yes | **no** (stops at 15° S; no value at 14.5° S) | `epacif.0p16`, `gsouth.0p25` |
| Alaska: Gulf, Juneau, Cook Inlet, Bering Sea | yes | **no** (stops at 52.5° N) | `arctic.9km` |
| Arctic coast of Alaska | no value | no | no value |
| Chesapeake Bay, Puget Sound | **no** | **no** | no |
| Great Lakes (Michigan, Erie) | **no** | **no** | no |

- The Arctic coast is inside the `global.0p25` and `arctic.9km` grids. December
  sea ice is the likely reason for the empty value; not checked in summer.
- **Bays, sounds and the Great Lakes have no waves in this model.** A camera there
  must show nothing, not calm water. NOAA has a separate Great Lakes wave model; it
  was not looked at.
- The regional files hold values only in their own strip of sea (5% of the
  `epacif` grid), so they need stitching. They are small (80 to 250 KB for the six
  fields), but not worth that.

## Proposed encoding for the browser

One grey 8-bit PNG per time step, north up, its value planes **stacked on top of
each other**. The radar map (DAN-646) already loads grey PNGs of values into a
texture, so the same loader works. **Byte 0 always means "no value".**

| Layer | Planes, top to bottom | Value |
| --- | --- | --- |
| Wind | U (to the east), V (to the north), gust | `(byte - 128) * 0.5` m/s for U and V, to ±63.5; `(byte - 1) * 0.5` m/s for gust |
| Waves, and again for swell 1 | height, period, east part, north part of the direction **of travel** | `(byte - 1) * 0.1` m and s, to 25.4; `(byte - 128) / 127` for the two parts |
| Radar | reflectivity | 0 radar does not see here, 1 no echo, else `(byte - 2) / 2 - 32` dBZ |

A direction is never sent as an angle: halfway between 350° and 10° a texture
would read 180°. The shader must also not blend across byte 0, or coasts and edges
get a false strong wind (byte 0 would read as -64 m/s): sample with `NEAREST` and
blend the four neighbours itself, leaving out the empty ones.

Sizes measured (gzip and brotli of the bare bytes were 12 to 29% larger than the
PNG for wind and waves, so nothing is gained by a format of our own; an RGB PNG is
the same size as the stacked one):

| Texture | Pixels per plane | Step | Size |
| --- | --- | --- | --- |
| HRRR wind | 592 x 256 | 0.125° | 146 KB |
| **HRRR wind** | **1184 x 512** | **0.0625°** (about 7 km) | **475 KB** |
| HRRR wind, U and V in steps of 0.25 m/s | 1184 x 512 | 0.0625° | 561 KB |
| HRRR wind, near full detail | 2368 x 1024 | 0.03125° | 1,394 KB |
| **GFS wind, US and its islands** | **640 x 361** | **0.25°** | **207 KB** |
| GFS wind, whole world | 1440 x 721 | 0.25° | 826 KB |
| **Waves, US and its islands** | **640 x 361** | **0.25°** | **224 KB** |
| **Swell 1, the same** | **640 x 361** | **0.25°** | **267 KB** |
| Waves / swell 1, 15 to 52.5 N, 135 to 60 W | 451 x 226 | 1/6° | 74 / 83 KB |
| Radar, lower 48, half detail (strongest of 4) | 3500 x 1750 | 0.02° | 362 KB |
| Radar, lower 48, full detail | 7000 x 3500 | 0.01° | 1,196 KB |

Rounding to 0.5 m/s moves the direction by at most 1.4° (95 of 100 points) above
8 m/s, 2.8° from 4 to 8, and 5.7° from 2 to 4. That is under the differences
between the models, so 0.5 is fine. Everything fitted in a byte that night; the
fastest wind was 29 m/s, so nothing near the 63.5 limit was tried.

These are lat/lon grids. On a Web Mercator map the shader must work out the
latitude of each pixel; stretching the picture between its corners puts it in the
wrong place.

## Recommendation for the weather service

**Use wgrib2 for all of it.** It is one program, called per file, with no state.

**Image.** The `wgrib2` stage of `weather/trial/Dockerfile`: Debian 13 slim by
digest; wgrib2 v3.8.0, NCEPLIBS-g2c v2.3.0 and NCEPLIBS-ip v5.4.1 from NOAA's
GitHub, each checked by SHA-256. Copy the binary, `libg2c.so` and the five Debian
libraries into the service's image. Debian's own packages are not pinned.

**Commands.** Wind, joined in the order U, V, gust (V must directly follow U, or
they are not treated as a wind):

```bash
wgrib2 hrrr.grib2 -set_grib_type s -new_grid_winds earth -new_grid_interpolation bilinear \
  -new_grid latlon 226:1184:0.0625 21:512:0.0625 ll.grib2
wgrib2 ll.grib2 -no_header -little_endian -order we:sn -bin wind.f32
```

GFS wind, waves and radar are on lat/lon grids already. Decode, then cut rows and
columns out in our own code; nothing is resampled, so no wave direction is averaged:

```bash
wgrib2 file.grib2 -no_header -little_endian -order we:sn -bin values.f32
```

The output is 32-bit floats, west to east, then **south to north**, one field after
the other; `9.999e20` means no value. Radar uses -999 (not seen) and -99 (no echo).

**Grids and cadence.**

| Layer | Source | Grid | When | Fetched per day |
| --- | --- | --- | --- | --- |
| Wind, lower 48 | HRRR 1 and 2 hours ahead | 1184 x 512 | hourly, look from minute 50 | about 290 MB |
| Wind elsewhere, and as the backdrop | GFS, hours 4 to 16 of each run | 640 x 361 | 4 times a day, look from 3 h 30 | about 130 MB |
| Waves and swell 1 | `global.0p25`, hours 4 to 16 | 640 x 361 | with GFS | about 200 MB |
| Radar, if we leave NOAA's map server | MRMS base reflectivity, five regions | 3500 x 1750 for the lower 48 | every 2 min | about 1.4 GB |

- Hours 4 to 16 cover the time until the next run arrives, and one missed run.
  Amounts are the sizes above times the number of files.
- Look for the `.idx`, not the big file, and leave at least a minute between
  looks. NOAA also announces new files on SNS (Lambda and SQS only), so not needed.
- Use the buckets, never NOMADS.
- CPU is not a concern: an HRRR hour takes 0.7 s to regrid, a wave file 0.6 s.
  Allow 512 MB of memory; the most used at the recommended sizes was 266 MB, by
  wgrib2 alone.
- Keep the last good texture when a fetch fails, and always show the valid time and
  the word "model" or "forecast".
- Keep checks 1 and 2 as tests in the service: they catch a lost
  `-new_grid_winds earth` at once. (Found when building it, DAN-652: onto a
  latitude and longitude grid wgrib2 turns the winds with or without that option.
  What loses the turn is U and V not taken as a pair, which `-new_grid_vectors none`
  or another field between them does. The service's test covers that.)

## Terms, as read on 2026-12-21

**Data.** The AWS registry pages of
[HRRR](https://registry.opendata.aws/noaa-hrrr-pds/),
[GFS](https://registry.opendata.aws/noaa-gfs-bdp-pds/) and
[MRMS](https://registry.opendata.aws/noaa-mrms-pds/) carry the same text: NOAA asks
for attribution for unaltered data, no endorsement by or affiliation with NOAA may
be implied, and modified data must not be presented as original NOAA data. The
[NWS disclaimer](https://www.weather.gov/disclaimer) puts NWS information in the
public domain, free for any lawful purpose, on the same conditions, and asks not to
retry a missing file the next second. Our textures are regridded and rounded, so say
"Based on NOAA HRRR, GFS and MRMS data", not "NOAA data".

**Tools.** wgrib2 is part public domain and part GNU GPL
(`wgrib2/LICENSE-wgrib2` in v3.8.0; one file is Apache 2). NCEPLIBS-g2c and
NCEPLIBS-ip are LGPL 3.0 by their licence files. As we read them, running wgrib2 as
a separate program on our own server puts no duty on our code. Publishing an image
that contains it does: the licences and source must then be offered. So run it as a
program, do not link its library, and keep the image private. This is our reading,
not legal advice.

## What failed on the way

- g2c built as a static library: wgrib2's build looks only for the shared one
  (`g2c::g2c`). Building g2c shared fixed it.
- The first memory figures were wrong (667 MB for everything): a child process
  inherits its parent's peak on Linux. GNU `time` gives the real ones.
- The first run stopped at the waves on a bug in the trial's own reading of
  `-lon` output, since fixed. The decoding was not at fault.

## Not proven

- Hurricane-strength winds, summer waves and Alaskan ice: one December night only.
- HRRR for Alaska (its own files in the same bucket): seen, not decoded.
- Running for days: missed runs, half-written files, late files.
- ARM servers. Only x86-64 was built.
- Drawing any of these textures in a browser.
- conda-forge also packages wgrib2 3.8.0. It was not tried: it brings MySQL and
  NetCDF libraries we do not need.
