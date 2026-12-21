"""The NOAA decoder trial (DAN-649): fetch real files, decode them with wgrib2, check and measure.

Wired to nothing. Run it in the container beside it; see docs/weather-decoder-trial.md.
Writes results.json and the encoded textures to the folder given (default /out).
"""
import gzip
import io
import json
import os
import re
import subprocess
import sys
import time
import urllib.error
import urllib.request
from datetime import datetime, timedelta, timezone

import brotli
import numpy as np
from PIL import Image

HRRR = 'https://noaa-hrrr-bdp-pds.s3.amazonaws.com'
GFS = 'https://noaa-gfs-bdp-pds.s3.amazonaws.com'
MRMS = 'https://noaa-mrms-pds.s3.amazonaws.com'
OUT = sys.argv[1] if len(sys.argv) > 1 else '/out'
WORK = os.path.join(OUT, 'work')
UNDEFINED = 9.0e20  # wgrib2 writes 9.999e20 where there is no value
WIND = ['UGRD:10 m above ground', 'VGRD:10 m above ground', 'GUST:surface']
WAVES = ['HTSGW:surface', 'PERPW:surface', 'DIRPW:surface',
         'SWELL:1 in sequence', 'SWPER:1 in sequence', 'SWDIR:1 in sequence']
results = {}


def note(section, **values):
    results.setdefault(section, {}).update(values)
    print(f'[{section}]', json.dumps(values), flush=True)


# --- fetching ---------------------------------------------------------------

def get(url, first=None, last=None):
    headers = {'User-Agent': 'weather-decoder-trial'}
    if first is not None:
        headers['Range'] = f'bytes={first}-{"" if last is None else last}'
    for attempt in range(3):
        try:
            with urllib.request.urlopen(urllib.request.Request(url, headers=headers), timeout=60) as r:
                if first is not None and r.status != 206:
                    raise RuntimeError(f'asked for a range, got {r.status}')
                return r.read()
        except urllib.error.HTTPError as e:
            if e.code < 500 or attempt == 2:
                raise
        except OSError:
            if attempt == 2:
                raise
        time.sleep(5)


def index(url):
    """The .idx beside a file: [(first byte, last byte, 'UGRD:10 m above ground'), ...]."""
    rows = [line.split(':') for line in get(url + '.idx').decode().splitlines()]
    starts = [int(r[1]) for r in rows]
    ends = [s - 1 for s in starts[1:]] + [None]
    return [(s, e, f'{r[3]}:{r[4]}') for r, s, e in zip(rows, starts, ends)]


def fetch(section, url, wanted, name):
    """Only the wanted fields of a file, joined in the order asked for (V must follow its U)."""
    started = time.time()
    rows = index(url)
    parts = []
    for want in wanted:
        first, last, _ = next(r for r in rows if r[2] == want)
        parts.append(get(url, first, last))
    path = os.path.join(WORK, name)
    with open(path, 'wb') as f:
        f.write(b''.join(parts))
    note(section, url=url, bytes_fetched=dict(zip(wanted, map(len, parts))),
         bytes_total=sum(map(len, parts)), fetch_seconds=round(time.time() - started, 2))
    return path


def listing(bucket, prefix):
    """(key, size, when stored) of the first 1000 files under a prefix; a day of radar is about 720."""
    text = get(f'{bucket}/?list-type=2&max-keys=1000&prefix={prefix}').decode()

    def tag(c, name):
        return re.search(f'<{name}>(.*?)</{name}>', c)[1]
    return [(tag(c, 'Key'), int(tag(c, 'Size')), datetime.fromisoformat(tag(c, 'LastModified').replace('Z', '+00:00')))
            for c in re.findall('<Contents>(.*?)</Contents>', text)]


# --- wgrib2 -----------------------------------------------------------------

def wgrib2(*args, ok=(0,)):
    """Runs it; returns (what it printed, seconds, peak memory in MB)."""
    # GNU time starts it, so that the memory measured is wgrib2's and not this script's.
    memory = os.path.join(WORK, 'memory')
    started = time.time()
    p = subprocess.run(['/usr/bin/time', '-q', '-f', '%M', '-o', memory, 'wgrib2', *map(str, args)],
                       stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    seconds = round(time.time() - started, 3)
    if p.returncode not in ok:
        raise RuntimeError(f'wgrib2 {args} answered {p.returncode}: {p.stdout[-2000:]}')
    with open(memory) as f:
        return p.stdout, seconds, round(int(f.read()) / 1024)


RAW = ['-no_header', '-little_endian']


def floats(path, ny, nx):
    a = np.fromfile(path, '<f4').reshape(-1, ny, nx).astype('f8')
    a[a > UNDEFINED] = np.nan
    return a


def decode(section, path, ny, nx):
    """Every message as numbers on the file's own grid, south to north."""
    raw = path + '.bin'
    _, seconds, mb = wgrib2(path, *RAW, '-order', 'we:sn', '-bin', raw)
    note(section, decode_seconds=seconds, decode_peak_mb=mb, native_grid=[nx, ny])
    return floats(raw, ny, nx)


def regrid(section, path, lon0, nx, dx, lat0, ny, dy, how='bilinear'):
    """Every message on a lat/lon grid, with the winds turned to true east and north."""
    grib, raw = path + '.ll', path + '.ll.bin'
    _, a, mb = wgrib2(path, '-set_grib_type', 's', '-new_grid_winds', 'earth', '-new_grid_interpolation', how,
                      '-new_grid', 'latlon', f'{lon0}:{nx}:{dx}', f'{lat0}:{ny}:{dy}', grib)
    _, b, _ = wgrib2(grib, *RAW, '-order', 'we:sn', '-bin', raw)
    note(section, **{f'regrid_{nx}x{ny}': {'seconds': round(a + b, 3), 'peak_mb': mb}})
    return floats(raw, ny, nx)


def describe(section, path):
    text, _, _ = wgrib2(path, '-var', '-lev', '-ftime', '-packing', '-code_table_5.0', '-vector_dir', '-bitmap')
    grid, _, _ = wgrib2(path, '-d', '1', '-grid')
    note(section, messages=[line.split(':', 2)[2] for line in text.splitlines() if line.count(':') > 2],
         grid=' '.join(grid.split()))
    m = re.search(r'\((\d+) x (\d+)\)', grid)
    return int(m[2]), int(m[1])


# --- directions -------------------------------------------------------------

def from_direction(u, v):
    """Where the wind comes from, degrees true, as forecasters and airports say it."""
    return np.degrees(np.arctan2(-u, -v)) % 360


def turn(a, b):
    """a - b, the short way round, -180..180."""
    return (a - b + 180) % 360 - 180


def spread(d):
    d = d[np.isfinite(d)]
    if not d.size:
        return {'n': 0}
    return {'n': int(d.size), 'mean': round(float(d.mean()), 2), 'median': round(float(np.median(d)), 2),
            'mean_abs': round(float(np.abs(d).mean()), 2), 'p90_abs': round(float(np.percentile(np.abs(d), 90)), 2)}


def sample(grid, y, x):
    """Bilinear at row y, column x (fractions allowed); no value outside the grid."""
    j, i = np.floor(y).astype(int), np.floor(x).astype(int)
    ok = (j >= 0) & (i >= 0) & (j < grid.shape[0] - 1) & (i < grid.shape[1] - 1)
    j, i = np.where(ok, j, 0), np.where(ok, i, 0)
    fy, fx = y - j, x - i
    got = (grid[j, i] * (1 - fy) * (1 - fx) + grid[j, i + 1] * (1 - fy) * fx
           + grid[j + 1, i] * fy * (1 - fx) + grid[j + 1, i + 1] * fy * fx)
    return np.where(ok, got, np.nan)


# HRRR's grid, from its own description: a Lambert cone on a sphere.
R, LAT1, LONV, LA1, LO1, STEP = 6371229.0, 38.5, 262.5, 21.138123, 237.280472, 3000.0
CONE = np.sin(np.radians(LAT1))


def lambert(lat, lon):
    """Our own sums, to check wgrib2 against: row and column on HRRR's grid."""
    f = np.cos(np.radians(LAT1)) * np.tan(np.pi / 4 + np.radians(LAT1) / 2) ** CONE / CONE

    def xy(la, lo):
        rho = R * f / np.tan(np.pi / 4 + np.radians(la) / 2) ** CONE
        a = CONE * np.radians(turn(lo, LONV))
        return rho * np.sin(a), -rho * np.cos(a)
    x, y = xy(np.asarray(lat, 'f8'), np.asarray(lon, 'f8'))
    x0, y0 = xy(LA1, LO1)
    return (y - y0) / STEP, (x - x0) / STEP


def own_hrrr(u, v, lat, lon):
    """HRRR wind at points by our own sums: (u, v) as in the file, and turned to true north."""
    j, i = lambert(lat, lon)
    gu, gv = sample(u, j, i), sample(v, j, i)
    a = CONE * np.radians(turn(np.asarray(lon), LONV))
    return (gu, gv), (gu * np.cos(a) + gv * np.sin(a), gv * np.cos(a) - gu * np.sin(a))


AIRPORTS = ('KBOS KPWM KBGR KJFK KACY KORF KILM KCHS KJAX KMIA KTPA KATL KBUF KPIT KCLE KDTW KORD KMSP KDLH KSTL KMEM '
            'KMSY KHOU KGLS KDFW KOKC KICT KOMA KFAR KBIS KRAP KDEN KAMA KELP KABQ KPHX KSLC KBIL KGTF KBOI KGEG '
            'KSEA KPDX KAST KEUG KSFO KOAK KSAC KFAT KLAX KSAN KLAS KRNO KEKA KBTV KALB KSYR KRIC KCRP KBRO').split()
BANDS = [(235, 247), (247, 257), (257, 268), (268, 280), (280, 295)]


def check_airports(valid, hrrr, gfs):
    """Airport reports made within 15 minutes of the valid time, wind of 8 knots or more."""
    url = ('https://aviationweather.gov/api/data/metar?format=json&hours=1&ids=' + ','.join(AIRPORTS)
           + valid.strftime('&date=%Y%m%d_%H%M'))
    best = {}
    for m in json.loads(get(url)):
        away = abs(m['obsTime'] - valid.timestamp())
        if isinstance(m.get('wdir'), int) and (m.get('wspd') or 0) >= 8 and away <= 900:
            if m['icaoId'] not in best or away < best[m['icaoId']][0]:
                best[m['icaoId']] = (away, m)
    obs = sorted((m for _, m in best.values()), key=lambda m: m['lon'])
    lat, lon = np.array([m['lat'] for m in obs]), np.array([m['lon'] for m in obs]) % 360
    said = np.array([m['wdir'] for m in obs], 'f8')
    knots = np.array([m['wspd'] for m in obs], 'f8')
    raw, turned = hrrr(lat, lon)
    d_raw, d_turned, d_gfs = (from_direction(*w) for w in (raw, turned, gfs(lat, lon)))
    speed = np.hypot(*turned) * 1.943844
    west, east = lon < 252, lon > 273
    note('airports', valid=valid.isoformat(), at_least_knots=8,
         turned=spread(turn(d_turned, said)), as_in_file=spread(turn(d_raw, said)), gfs=spread(turn(d_gfs, said)),
         east={'turned': spread(turn(d_turned, said)[east]), 'as_in_file': spread(turn(d_raw, said)[east])},
         west={'turned': spread(turn(d_turned, said)[west]), 'as_in_file': spread(turn(d_raw, said)[west])},
         speed_knots=spread(speed - knots),
         rows=[{'id': m['icaoId'], 'lon': round(m['lon'], 1), 'said': int(s), 'kt': int(k), 'hrrr': round(float(t)),
                'unturned': round(float(r)), 'gfs': round(float(g)), 'hrrr_kt': round(float(q), 1)}
               for m, s, k, t, r, g, q in zip(obs, said, knots, d_turned, d_raw, d_gfs, speed)])


# --- encoding for the browser -------------------------------------------------

def to_bytes(a, step, zero):
    """0 is 'no value'; else value = (byte - zero) * step. Returns the bytes and how many values did not fit."""
    b = np.round(a / step) + zero
    cut = int(np.nansum((b < 1) | (b > 255)))
    return np.where(np.isfinite(b), np.clip(b, 1, 255), 0).astype('u1'), cut


def sizes(name, planes):
    """The same bytes as one grey PNG (planes on top of each other), an RGB PNG, and bare with gzip or brotli."""
    planes = [p[::-1] for p in planes]  # north first
    stacked = np.concatenate(planes)

    def png(image):
        f = io.BytesIO()
        image.save(f, 'PNG', optimize=True)
        return f.getvalue()
    grey = png(Image.fromarray(stacked))
    with open(os.path.join(OUT, name + '.png'), 'wb') as f:
        f.write(grey)
    assert np.array_equal(np.asarray(Image.open(io.BytesIO(grey))), stacked)
    row = {'plane': list(planes[0].shape[::-1]), 'planes': len(planes), 'raw': stacked.nbytes, 'grey_png': len(grey),
           'gzip': len(gzip.compress(stacked.tobytes(), 9)), 'brotli': len(brotli.compress(stacked.tobytes(), quality=9))}
    if len(planes) == 3:
        row['rgb_png'] = len(png(Image.fromarray(np.dstack(planes))))
    note('textures', **{name: row})


def wind_texture(name, u, v, gust, step=0.5):
    (bu, cu), (bv, cv) = to_bytes(u, step, 128), to_bytes(v, step, 128)
    bg, cg = to_bytes(gust, 0.5, 1)
    sizes(name, [bu, bv, bg])
    speed = np.hypot(u, v)
    back = from_direction((bu.astype('f8') - 128) * step, (bv.astype('f8') - 128) * step)
    error = np.abs(turn(back, from_direction(u, v)))
    groups = {'2-4 m/s': (speed > 2) & (speed < 4), '4-8 m/s': (speed >= 4) & (speed < 8), 'over 8 m/s': speed >= 8}
    note('wind_rounding', **{name: {
        'step': step, 'did_not_fit': cu + cv + cg, 'fastest_m_s': round(float(np.nanmax(speed)), 1),
        'no_value_share': round(float(np.isnan(u).mean()), 3),
        'direction_p95_degrees': {k: round(float(np.percentile(error[m], 95)), 1) for k, m in groups.items() if m.any()}}})


def wave_texture(name, height, period, direction):
    """Height, period, and the way the waves travel as an arrow of length 1 (never the angle itself)."""
    towards = np.radians(direction + 180)  # the files say where waves come from
    planes = [to_bytes(height, 0.1, 1), to_bytes(period, 0.1, 1),
              to_bytes(np.sin(towards), 1 / 127, 128), to_bytes(np.cos(towards), 1 / 127, 128)]
    sizes(name, [p for p, _ in planes])
    note('wave_did_not_fit', **{name: sum(c for _, c in planes)})


# --- the products -------------------------------------------------------------

def exists(url):
    try:
        get(url + '.idx')
        return True
    except urllib.error.HTTPError as e:
        if e.code in (403, 404):
            return False
        raise


def newest_gfs(now):
    """The newest run whose wind and waves are both there for 6 hours ahead."""
    t = now.replace(minute=0, second=0, microsecond=0)
    t -= timedelta(hours=t.hour % 6)
    for _ in range(5):
        base = f'{GFS}/gfs.{t:%Y%m%d}/{t:%H}'
        if (exists(f'{base}/atmos/gfs.t{t:%H}z.pgrb2.0p25.f006')
                and exists(f'{base}/wave/gridded/gfswave.t{t:%H}z.global.0p25.f006.grib2')):
            return t
        t -= timedelta(hours=6)
    raise RuntimeError('no GFS run found')


def wind(now, run):
    # The newest hour that HRRR has already analysed, so that airports have reported for it too.
    hours = [now.replace(minute=0, second=0, microsecond=0) - timedelta(hours=h) for h in range(1, 12)]
    valid = next(t for t in hours if exists(f'{HRRR}/hrrr.{t:%Y%m%d}/conus/hrrr.t{t:%H}z.wrfsfcf00.grib2'))
    ahead = int((valid - run).total_seconds() // 3600)
    h = fetch('hrrr', f'{HRRR}/hrrr.{valid:%Y%m%d}/conus/hrrr.t{valid:%H}z.wrfsfcf00.grib2', WIND, 'hrrr.grib2')
    g = fetch('gfs', f'{GFS}/gfs.{run:%Y%m%d}/{run:%H}/atmos/gfs.t{run:%H}z.pgrb2.0p25.f{ahead:03d}', WIND, 'gfs.grib2')
    hu, hv, _ = decode('hrrr', h, *describe('hrrr', h))
    gu, gv, gg = decode('gfs', g, *describe('gfs', g))

    def gfs_at(lat, lon):
        return [sample(np.concatenate([a, a[:, :1]], 1), (lat + 90) * 4, lon * 4) for a in (gu, gv)]

    # wgrib2 against our own sums, and the two models at the same points and time.
    lat, lon = np.meshgrid(np.arange(21, 53.01, 0.25), np.arange(226, 299.01, 0.25), indexing='ij')
    ru, rv, _ = regrid('hrrr', h, 226, 293, 0.25, 21, 129, 0.25)
    raw, own = own_hrrr(hu, hv, lat, lon)
    miss = np.hypot(ru - own[0], rv - own[1])
    note('wgrib2_against_own_sums', points=int(np.isfinite(miss).sum()), max_m_s=round(float(np.nanmax(miss)), 4),
         mean_m_s=round(float(np.nanmean(miss)), 5),
         only_one_has_a_value=int((np.isnan(ru) != np.isnan(own[0])).sum()))
    fu, fv = gfs_at(lat, lon)
    windy = (np.hypot(ru, rv) > 5) & (np.hypot(fu, fv) > 5)
    d_ok = np.where(windy, turn(from_direction(ru, rv), from_direction(fu, fv)), np.nan)
    d_raw = np.where(windy, turn(from_direction(*raw), from_direction(fu, fv)), np.nan)
    note('hrrr_against_gfs', valid=valid.isoformat(), gfs_run=run.isoformat(), both_over_m_s=5,
         turned=spread(d_ok), as_in_file=spread(d_raw),
         speed_m_s=spread(np.where(windy, np.hypot(ru, rv) - np.hypot(fu, fv), np.nan)),
         bands=[{'lon': [a - 360, b - 360], 'expected_error_as_in_file': round(float(-CONE * ((a + b) / 2 - LONV)), 1),
                 'turned': spread(d_ok[:, m]), 'as_in_file': spread(d_raw[:, m])}
                for a, b in BANDS for m in [(lon[0] >= a) & (lon[0] < b)]])
    check_airports(valid, lambda la, lo: own_hrrr(hu, hv, la, lo), gfs_at)

    for nx, ny, step in ((592, 256, 0.125), (1184, 512, 0.0625), (2368, 1024, 0.03125)):
        u, v, gust = regrid('hrrr', h, 226, nx, step, 21, ny, step)
        wind_texture(f'hrrr_{nx}x{ny}', u, v, gust)
        if nx == 1184:
            wind_texture(f'hrrr_{nx}x{ny}_quarter', u, v, gust, 0.25)
    wind_texture('gfs_global_1440x721', gu, gv, gg)
    # Guam to Bermuda, American Samoa to the Arctic coast: rows and columns cut out, nothing resampled.
    wind_texture('gfs_us_640x361', *(a[300:661, 560:1200] for a in (gu, gv, gg)))


# A point in open water for each, a little off the coast.
WATERS = {
    'Maine': (43.5, -69.0), 'New York': (40.2, -73.2), 'Chesapeake Bay mouth': (36.8, -75.6),
    'Chesapeake Bay': (38.5, -76.4), 'Miami': (25.7, -79.7), 'Tampa': (27.6, -83.5), 'Galveston': (28.8, -94.5),
    'San Diego': (32.5, -118.0), 'San Francisco': (37.6, -123.2), 'Seattle coast': (47.5, -125.2),
    'Puget Sound': (47.6, -122.4), 'Honolulu': (21.0, -158.0), 'San Juan': (18.7, -66.0), 'Guam': (13.4, 144.5),
    'American Samoa': (-14.5, -170.6), 'Cook Inlet': (59.5, -152.8), 'Gulf of Alaska': (58.5, -148.0),
    'Juneau coast': (57.5, -137.0), 'Bering Sea': (60.0, -172.0), 'North Slope': (71.5, -155.0),
    'Lake Michigan': (43.0, -87.0), 'Lake Erie': (42.0, -81.5),
}


def waves(run):
    base = f'{GFS}/gfs.{run:%Y%m%d}/{run:%H}/wave/gridded/gfswave.t{run:%H}z'
    grids = {}
    for name in ('global.0p16', 'global.0p25', 'atlocn.0p16', 'epacif.0p16', 'wcoast.0p16', 'arctic.9km', 'gsouth.0p25'):
        section = 'waves_' + name
        path = fetch(section, f'{base}.{name}.f006.grib2', WAVES, name + '.grib2')
        shape = describe(section, path)
        # Ask wgrib2 itself for the nearest value at each place, whatever the grid.
        points = [a for la, lo in WATERS.values() for a in ('-lon', lo, la)]
        text, _, _ = wgrib2(path, '-d', '1', *points)
        got = [tuple(map(float, p)) for p in re.findall(r'lon=([-\d.]+),lat=([-\d.]+),val=(-?[\d.]+(?:e[-+]\d+)?)', text)]
        assert len(got) == len(WATERS), text
        note('wave_waters', **{name: {
            place: round(v, 1) if abs(gla - la) < 0.3 and abs(turn(glo, lo)) < 0.6 and v < UNDEFINED else None
            for (place, (la, lo)), (glo, gla, v) in zip(WATERS.items(), got)}})
        grids[name] = decode(section, path, *shape)
        note(section, share_with_a_value={w: round(float(np.isfinite(a).mean()), 3) for w, a in zip(WAVES, grids[name])})

    # Which way does a wave direction point? Waves the wind is raising now run with the wind.
    path = fetch('wave_direction', f'{base}.global.0p25.f006.grib2',
                 ['UGRD:surface', 'VGRD:surface', 'WVDIR:surface', 'WVHGT:surface'], 'sense.grib2')
    u, v, wvdir, wvhgt = decode('wave_direction', path, 721, 1440)
    strong = (np.hypot(u, v) > 12) & (wvhgt > 1.5)
    note('wave_direction', wind_waves_minus_where_the_wind_comes_from=spread(
        np.where(strong, turn(wvdir, from_direction(u, v)), np.nan)))
    check_buoys(run + timedelta(hours=6), grids['global.0p25'])

    # Cut out, not resampled, so no direction is ever averaged.
    us = grids['global.0p25'][:, 300:661, 560:1200]
    wave_texture('waves_us_640x361', *us[:3])
    wave_texture('swell1_us_640x361', *us[3:])
    south = min(map(float, re.search(r'lat (-?[\d.]+) to (-?[\d.]+)', results['waves_global.0p16']['grid']).groups()))
    j = round((15 - south) * 6)
    conus = grids['global.0p16'][:, j:j + 226, 1350:1801]  # 15 to 52.5 N, 135 to 60 W
    wave_texture('waves_conus_451x226', *conus[:3])
    wave_texture('swell1_conus_451x226', *conus[3:])


BUOYS = {'46042': (36.785, -122.396), '46059': (38.094, -129.951), '46005': (46.134, -131.079), '46089': (45.936, -125.793),
         '46086': (32.499, -118.052), '46001': (56.232, -147.949), '51001': (24.453, -162.008), '51002': (17.070, -157.746),
         '41010': (28.878, -78.467), '41002': (31.743, -74.955), '41047': (27.465, -71.452), '44011': (41.093, -66.562),
         '44025': (40.258, -73.175), '42001': (25.926, -89.662), '42002': (26.055, -93.646), '42036': (28.501, -84.508),
         '44014': (36.603, -74.837), '41043': (21.026, -64.793), '46047': (32.388, -119.525), '46035': (57.034, -177.468)}


def check_buoys(valid, grid):
    """NDBC says where waves of the dominant period come from. The nearest report within 3 hours is used."""
    rows = []
    for buoy, (lat, lon) in BUOYS.items():
        try:
            text = get(f'https://www.ndbc.noaa.gov/data/realtime2/{buoy}.txt').decode()
        except OSError:
            continue
        near = None
        for line in text.splitlines()[2:200]:
            c = line.split()
            t = datetime(*map(int, c[:5]), tzinfo=timezone.utc)
            if 'MM' not in (c[8], c[9], c[11]) and (near is None or abs(t - valid) < abs(near[0] - valid)):
                near = (t, float(c[8]), float(c[9]), int(c[11]))
        if near is None or abs(near[0] - valid) > timedelta(hours=3):
            continue
        height, period, direction = (float(a[round((lat + 90) * 4), round((lon % 360) * 4)]) for a in grid[:3])
        rows.append({'id': buoy, 'at': near[0].strftime('%H:%M'), 'height_m': near[1], 'period_s': near[2], 'from': near[3],
                     'model_height_m': round(height, 1), 'model_period_s': round(period, 1), 'model_dirpw': round(direction)})
    note('buoys', valid=valid.isoformat(), rows=rows,
         direction=spread(np.array([turn(r['model_dirpw'], r['from']) for r in rows], 'f8')),
         height_m=spread(np.array([r['model_height_m'] - r['height_m'] for r in rows], 'f8')))


def radar(now):
    for region in ('CONUS', 'ALASKA', 'HAWAII', 'CARIB', 'GUAM'):
        section = 'mrms_' + region.lower()
        key = listing(MRMS, f'{region}/MergedBaseReflectivityQC_00.50/{now:%Y%m%d}/')[-1][0]
        started = time.time()
        packed = get(f'{MRMS}/{key}')
        path = os.path.join(WORK, region + '.grib2')
        with open(path, 'wb') as f:
            f.write(gzip.decompress(packed))
        note(section, url=f'{MRMS}/{key}', bytes_total=len(packed), bytes_unpacked=os.path.getsize(path),
             fetch_seconds=round(time.time() - started, 2))
        ny, nx = describe(section, path)
        dbz = decode(section, path, ny, nx)[0]
        real = dbz[dbz > -90]
        note(section, no_radar_here=round(float((dbz == -999).mean()), 4), no_echo=round(float((dbz == -99).mean()), 4),
             echo=round(real.size / dbz.size, 4), min_dbz=round(float(real.min()), 1), max_dbz=round(float(real.max()), 1))
        # 0 the radar does not see here, 1 it sees no echo, then -32 dBZ upwards in steps of 0.5
        b = np.where(dbz < -900, 0, np.where(dbz < -90, 1, np.clip(np.round((dbz + 32) * 2) + 2, 2, 255))).astype('u1')
        sizes(f'{section}_{nx}x{ny}', [b])
        if region == 'CONUS':  # the strongest of each four, so no storm core is lost
            sizes(f'{section}_{nx // 2}x{ny // 2}', [b.reshape(ny // 2, 2, nx // 2, 2).max((1, 3))])


def lags(now):
    """Minutes from a run's or a scan's own time to its file being there.

    The small .idx is written after its file, so its time is when the file could first be used
    (a big file's own time can be when its upload began). Radar has no .idx; its files are small."""
    def say(name, minutes):
        minutes = np.array(minutes, 'f8')
        note('lag_minutes', **{name: {'n': int(minutes.size), 'median': round(float(np.median(minutes)), 1),
                                      'min': round(float(minutes.min()), 1), 'max': round(float(minutes.max()), 1)}})

    def stored(url):
        try:
            with urllib.request.urlopen(urllib.request.Request(url, method='HEAD'), timeout=30) as r:
                return datetime.strptime(r.headers['Last-Modified'], '%a, %d %b %Y %H:%M:%S GMT').replace(tzinfo=timezone.utc)
        except urllib.error.HTTPError:
            return None

    def over(name, runs, url):
        seen = [(t, stored(url(t))) for t in runs]
        say(name, [(w - t).total_seconds() / 60 for t, w in seen if w])
    hour = now.replace(minute=0, second=0, microsecond=0)
    hourly = [hour - timedelta(hours=h) for h in range(2, 26)]
    six = [hour - timedelta(hours=hour.hour % 6 + 6 * n) for n in range(1, 13)]
    for f in (0, 1, 2, 18):
        over(f'hrrr f{f:02d}', hourly, lambda t: f'{HRRR}/hrrr.{t:%Y%m%d}/conus/hrrr.t{t:%H}z.wrfsfcf{f:02d}.grib2.idx')
    for f in (0, 6, 12, 48, 120):
        over(f'gfs wind f{f:03d}', six, lambda t: f'{GFS}/gfs.{t:%Y%m%d}/{t:%H}/atmos/gfs.t{t:%H}z.pgrb2.0p25.f{f:03d}.idx')
        over(f'gfs waves f{f:03d}', six, lambda t: f'{GFS}/gfs.{t:%Y%m%d}/{t:%H}/wave/gridded/gfswave.t{t:%H}z.global.0p25.f{f:03d}.grib2.idx')
    files = listing(MRMS, f'CONUS/MergedBaseReflectivityQC_00.50/{now:%Y%m%d}/')[-120:]
    times = [datetime.strptime(re.search(r'(\d{8}-\d{6})\.grib2', k)[1], '%Y%m%d-%H%M%S').replace(tzinfo=timezone.utc)
             for k, _, _ in files]
    say('mrms', [(w - t).total_seconds() / 60 for t, (_, _, w) in zip(times, files)])
    say('mrms between two files', [(b - a).total_seconds() / 60 for a, b in zip(times, times[1:])])


def main():
    os.makedirs(WORK, exist_ok=True)
    now = datetime.now(timezone.utc)
    note('about', started=now.isoformat(), cpus=os.cpu_count(), wgrib2=wgrib2('-version', ok=(0, 8))[0].strip(),
         config=[line for line in wgrib2('-config', ok=(0, 8))[0].splitlines() if line.strip()][:40])
    run = newest_gfs(now)
    failed = []
    for name, work in (('radar', lambda: radar(now)), ('wind', lambda: wind(now, run)),
                       ('waves', lambda: waves(run)), ('lags', lambda: lags(now))):
        try:
            work()
        except Exception as e:  # one product failing must not hide the others' numbers
            failed.append(name)
            note('failed', **{name: f'{type(e).__name__}: {e}'})
    with open(os.path.join(OUT, 'results.json'), 'w') as f:
        json.dump(results, f, indent=1)
    sys.exit(1 if failed else 0)


if __name__ == '__main__':
    main()
