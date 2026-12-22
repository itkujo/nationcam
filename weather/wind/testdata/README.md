# Recorded wind and sea

NOAA's own forecasts for 2026-12-21 07:00 UTC, as the service fetches them, for
`directions_test.go`:

- `hrrr.grib2`: HRRR, run 06 UTC, 1 hour ahead: U, V and gust
- `gfs.grib2`: GFS, run 00 UTC, 7 hours ahead: U, V and gust
- `gfswave.grib2`: GFS-Wave `global.0p25`, run 00 UTC, 7 hours ahead: wave
  height, period and direction (`HTSGW`, `PERPW`, `DIRPW`)

Packed smaller than NOAA's (`wgrib2 in -set_grib_type j -set_bin_prec 6 -grib_out out`,
steps of about 0.5 to 1 m/s for the wind, 6 degrees for the sea's direction):
grids and directions are untouched, but these are not original NOAA data.
