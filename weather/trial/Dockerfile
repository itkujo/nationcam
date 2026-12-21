# wgrib2 3.8.0 from NOAA's own source, with only what our files need: PNG (radar),
# JPEG 2000 and AEC (waves, and in case NOAA changes a packing) and the
# interpolation library.
FROM debian:trixie-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979 AS build
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl gcc gfortran g++ make cmake pkg-config \
      libpng-dev libopenjp2-7-dev libaec-dev libopenblas-serial-dev
WORKDIR /src
RUN get() { curl -fsSL -o t.tgz "https://github.com/NOAA-EMC/$1/archive/refs/tags/$2.tar.gz" \
      && echo "$3  t.tgz" | sha256sum -c - && mkdir "$1" && tar xzf t.tgz -C "$1" --strip-components=1; } \
 && get NCEPLIBS-g2c v2.3.0 8520a24c066500cfd0d07a05c6b7b0cb92383d1a4737cf6e79d9f4919c8e79ab \
 && get NCEPLIBS-ip v5.4.1 c80eab0a28a081a90051257490e4fc801a90f66cb9e2435119379649b4289577 \
 && get wgrib2 v3.8.0 39faebada36da5457c75f0980bb68fa299b221b3e6b335bb7d29006a35830c54
RUN cmake -S NCEPLIBS-g2c -B g2c -DCMAKE_BUILD_TYPE=Release -DBUILD_TESTING=OFF -DCMAKE_INSTALL_PREFIX=/opt/nceplibs \
      -DUSE_PNG=ON -DUSE_Jasper=OFF -DUSE_OpenJPEG=ON -DUSE_AEC=ON -DBUILD_STATIC_LIBS=OFF -DCMAKE_INSTALL_LIBDIR=lib -DUTILS=OFF \
 && cmake --build g2c -j"$(nproc)" && cmake --install g2c
RUN cmake -S NCEPLIBS-ip -B ip -DCMAKE_BUILD_TYPE=Release -DBUILD_TESTING=OFF -DCMAKE_INSTALL_PREFIX=/opt/nceplibs \
      -DBUILD_4=OFF -DBLA_VENDOR=OpenBLAS \
 && cmake --build ip -j"$(nproc)" && cmake --install ip
RUN CFLAGS=-I/opt/nceplibs/include cmake -S wgrib2 -B w -DCMAKE_BUILD_TYPE=Release -DBUILD_TESTING=OFF \
      -DCMAKE_PREFIX_PATH=/opt/nceplibs -DCMAKE_INSTALL_PREFIX=/opt/wgrib2 -DBLA_VENDOR=OpenBLAS \
      -DUSE_G2CLIB_LOW=ON -DUSE_IPOLATES=ON -DBUILD_LIB=OFF -DBUILD_SHARED_LIB=OFF -DBUILD_WGRIB=OFF \
 && cmake --build w -j"$(nproc)" && cmake --install w && strip /opt/wgrib2/bin/wgrib2

# What a weather service would ship: the one program and its libraries.
FROM debian:trixie-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979 AS wgrib2
RUN apt-get update && apt-get install -y --no-install-recommends \
      libpng16-16t64 libopenjp2-7 libaec0 libopenblas0-serial libgfortran5 \
 && rm -rf /var/lib/apt/lists/*
COPY --from=build /opt/wgrib2/bin/wgrib2 /usr/local/bin/wgrib2
COPY --from=build /opt/nceplibs/lib/libg2c.so* /usr/local/lib/
RUN ldconfig && ldd /usr/local/bin/wgrib2 && ! ldd /usr/local/bin/wgrib2 | grep 'not found'

# The trial's own measuring script on top.
FROM wgrib2 AS trial
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates time python3 python3-numpy python3-pil python3-brotli \
 && rm -rf /var/lib/apt/lists/*
COPY trial.py /trial.py
USER nobody
ENTRYPOINT ["python3", "/trial.py"]
