# MET Nordic land mask

`nordic-land.png` is a 1694 × 2134, 1-bit grayscale PNG: white is land, black is water. Pixel `(column, row)` samples `(−796000 + 1000*column, 1125000 − 1000*row)` metres in `+proj=lcc +lat_0=63 +lon_0=15 +lat_1=63 +lat_2=63 +R=6371000`. There is no half-cell offset, resampling, or anti-aliasing. Do not resize the mask for grid lookups.

## Regenerate

Python 3.11.18 with NumPy 2.4.6, pyshp 3.0.3 and Shapely 2.1.2 (GEOS 3.13.1) generated the asset. These are generation-only dependencies. Run from this directory after installing them:

```sh
for layer in land minor_islands lakes; do
  curl -fL -O "https://naturalearth.s3.amazonaws.com/10m_physical/ne_10m_${layer}.zip"
done
python generate_land_mask.py . nordic-land.png
```

The generator requires only the three local ZIPs (verified by SHA-256), unions land and minor islands, subtracts lakes, then samples MET pixel centers. The asset is 44,071 bytes; SHA-256 `26c0d0e4049c65349599ec5b7c018eef04fb88bc70e3a3ca7cbf40d59daa83e6` (zlib 1.4).

**Made with Natural Earth.** [Public domain](https://www.naturalearthdata.com/about/terms-of-use/): 1:10m [Land v5.1.1](https://www.naturalearthdata.com/downloads/10m-physical-vectors/10m-land/), [Minor Islands v4.1.0](https://www.naturalearthdata.com/downloads/10m-physical-vectors/10m-minor-islands/), [Lakes v5.0.0](https://www.naturalearthdata.com/downloads/10m-physical-vectors/10m-lakes/). Grid reference: [MET Nordic radar nowcasting](https://thredds.met.no/thredds/catalog/radarnowcasting/catalog.html). The source is cartographic, not a navigational shoreline.
