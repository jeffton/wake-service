#!/usr/bin/env python3
import argparse
import hashlib
import io
import struct
import zlib
from math import cos, pi, radians, sin, tan
from pathlib import Path
from zipfile import ZipFile

import numpy as np
import shapefile
from shapely import box, contains_xy, make_valid, union_all
from shapely.geometry import shape
from shapely.ops import transform

SOURCES = {
    "land": "e547d749445eaa0964aba76738090ec88f5e63c4585122170f98c67a7ea922dc",
    "minor_islands": "47c0b3ce26df7b4dbabdbb251023918cb2f5c83462a426288f1f253da7284db2",
    "lakes": "0803a06f9c3cb4671d89b68c48b142aad9366ba40f665245e12a913fbc61722a",
}
CLIP = box(-15, 50, 50, 83)
WIDTH, HEIGHT = 1694, 2134
X_FIRST, Y_FIRST, STEP = -796_000, 1_125_000, 1_000
LAT_0 = radians(63)
N = sin(LAT_0)
RHO_0 = 6_371_000 * cos(LAT_0) / N
TAN_0 = tan(pi / 4 + LAT_0 / 2)


def project(lon, lat):
    rho = RHO_0 * (TAN_0 / np.tan(pi / 4 + np.radians(lat) / 2)) ** N
    theta = N * np.radians(np.asarray(lon) - 15)
    return rho * np.sin(theta), RHO_0 - rho * np.cos(theta)


def polygons(geometry):
    if geometry.is_empty:
        return
    if geometry.geom_type == "Polygon":
        yield geometry
    elif geometry.geom_type in ("MultiPolygon", "GeometryCollection"):
        for part in geometry.geoms:
            yield from polygons(part)


def load_layer(directory, layer):
    name = f"ne_10m_{layer}"
    archive_path = directory / f"{name}.zip"
    archive_bytes = archive_path.read_bytes()
    if hashlib.sha256(archive_bytes).hexdigest() != SOURCES[layer]:
        raise ValueError(f"Unexpected Natural Earth archive: {archive_path}")
    with ZipFile(io.BytesIO(archive_bytes)) as archive:
        reader = shapefile.Reader(shp=io.BytesIO(archive.read(f"{name}.shp")))
        for record in reader.iterShapes(bbox=CLIP.bounds):
            geometry = shape(record.__geo_interface__)
            if not geometry.is_valid:
                geometry = make_valid(geometry)
            yield from polygons(geometry.intersection(CLIP))


def load_land(directory):
    land = union_all([*load_layer(directory, "land"), *load_layer(directory, "minor_islands")])
    lakes = union_all(list(load_layer(directory, "lakes")))
    return transform(project, land.difference(lakes))


def png_chunk(kind, data):
    return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))


def encode_png(mask):
    packed = np.packbits(mask, axis=1, bitorder="big")
    scanlines = b"".join(b"\0" + row.tobytes() for row in packed)
    header = struct.pack(">IIBBBBB", WIDTH, HEIGHT, 1, 0, 0, 0, 0)
    return (b"\x89PNG\r\n\x1a\n" + png_chunk(b"IHDR", header)
            + png_chunk(b"IDAT", zlib.compress(scanlines, level=9)) + png_chunk(b"IEND", b""))


def main():
    parser = argparse.ArgumentParser(description="Rasterize a 1-bit land mask for the MET Nordic 1 km radar grid.")
    parser.add_argument("source_directory", type=Path)
    parser.add_argument("output", type=Path)
    args = parser.parse_args()

    x = X_FIRST + np.arange(WIDTH) * STEP
    y = Y_FIRST - np.arange(HEIGHT) * STEP
    mask = contains_xy(load_land(args.source_directory), x[None, :], y[:, None])
    args.output.write_bytes(encode_png(mask))
    print(f"{WIDTH}×{HEIGHT}, 1 bit per pixel; {mask.sum():,} land pixels; {args.output.stat().st_size:,} bytes")


if __name__ == "__main__":
    main()
