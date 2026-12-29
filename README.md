# Wake Service

Wake is a small Go service that proxies YR location, precipitation nowcast, and ocean forecasts, adds caching, stores a trusted location, and exposes compact or JSON-readable weather responses for clients like Garmin watch faces and AI agents. It can also schedule a configurable cron command after a workout. Outside the area covered by YR Oceanforecast, marine data is fetched from Open-Meteo.

Weather and regional ocean data are provided by the [Norwegian Meteorological Institute (MET Norway)](https://api.met.no) under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). Wake combines the forecasts, translates conditions and normalizes precipitation probabilities. The global marine fallback is provided by [Open-Meteo](https://open-meteo.com/en/docs/marine-weather-api), using marine models from providers including [DWD](https://www.dwd.de/), Météo-France/Copernicus, ECMWF, and NOAA.

## Upstream caching

Wake shares upstream responses across `/weather` and `/sync`, including JSON and compact requests. Each URL has its own in-memory entry. Coordinates use four decimals. Concurrent misses for the same URL share a request. The merged forecast is assembled at request time so the current hour and Nowcast freshness remain correct.

- [Locationforecast](https://api.met.no/weatherapi/locationforecast/2.0/documentation): wait for both `Expires` and the minimum repeat interval (30 minutes for Nordic ensemble forecasts, three hours elsewhere). The [Nordic model](https://api.met.no/doc/locationforecast/datamodel) includes temperature percentiles in the complete response.
- [Oceanforecast](https://api.met.no/weatherapi/oceanforecast/2.0/documentation) and [Nowcast](https://api.met.no/weatherapi/nowcast/2.0/documentation): follow each response’s `Expires`. The two-minute interval applies when the header is absent and to Open-Meteo marine data.
- [THREDDS](https://thredds.met.no/thredds/catalog.html): serialize OPeNDAP access. Radar cells share the forecast catalog and observation time axes until the next five-minute boundary. Fixed grid slices are reused for the half-hour forecast window. A later `Expires` takes precedence.

After expiry Wake sends the previous `Last-Modified` as `If-Modified-Since`. HTTP 304 renews the cached body. Expired entries with validators remain available for revalidation for three hours; other expired entries are discarded on the next insertion. Wake logs HTTP 203 warnings and pauses upstream calls to a throttled host on HTTP 429 for `Retry-After` or one minute if unspecified. The [MET Weather API terms](https://api.met.no/doc/TermsOfService) require fewer than 20 requests per second across the application.

## Endpoints

All API calls require an `X-Api-Key` header. The radar PNG uses a temporary image ticket instead.

### `GET /location`

Returns only the latest stored location. Requires a `full` API key.

Response:

```json
{
  "lat": 59.1234,
  "lon": 10.1234,
  "precision": "reduced",
  "ts": 1779020000
}
```

### `POST /location`

Stores the location and retains updates from the past 24 hours in `dataDir/location.json`. The API response remains a single location. Requires a `full` API key. All parameters are supplied in the JSON body.

JSON body:

```json
{
  "lat": 59.1234,
  "lon": 10.1234,
  "precision": "reduced"
}
```

`precision` is optional and stored as supplied by the client. The local `location.json` file has the form `{"locations": [{"lat": 59.1234, "lon": 10.1234, "precision": "reduced", "ts": 1779020000}]}`. Expired entries are removed when a new position arrives; if updates stop, the last position remains available to the API.

### `GET /weather`

Fetches weather for supplied coordinates, or for the stored location when coordinates are omitted. Using the stored location requires a `full` API key. A `weather` API key may fetch weather only for supplied coordinates.

Query parameters:

- `lat` (float, optional).
- `lon` (float, optional).
- `format` (optional): `json` (default) or `compact`.

The response includes merged ocean + weather forecast data. Within MET’s Nordic radar coverage, the current entry uses fresh Nowcast readings for temperature, wind and UV when available. The weather icon follows Nowcast when either source predicts precipitation, retaining Locationforecast’s cloud detail for dry conditions. Open-Meteo is used for sea-surface temperature, wave height, and wave direction only when YR reports that the coordinates are outside its Oceanforecast coverage. Some of its marine datasets use an approximately 8 km grid; resolution varies by model. The fallback is suitable for weather reports, not coastal navigation. For inland points, YR's explicit “no data at the given location” response with an empty timeseries means marine data is unavailable; land weather is returned without an API error or a marine fallback. Other marine errors remain visible in the response. Times without location forecast data (ocean-only samples) are omitted. If YR Locationforecast fails or contains no usable weather entries, `/weather` and `/sync` return HTTP 502 with an error object and no `forecast` field. Upstream HTTP failures are not cached. Wake remembers a location outside Nowcast or Oceanforecast coverage for two minutes without retaining the HTTP 422 response. An unusable HTTP 200 remains an error until the source can be refreshed. Upstream errors and unavailable weather are logged with source and coordinates. The `compact` format uses fixed 13-field rows and returns at most 12 entries from `/weather`. The `json` format uses objects with named keys, including a `cloudCover` object with `total`, `low`, `medium`, and `high` fields when available; it returns all available forecast times. JSON forecast row timestamps are formatted in local time. Precipitation probability is reported as `precipitation1hour`, and the next-hour amount is reported as `precipitationAmount1hour` when available. Hourly precipitation comes from Locationforecast. Wake reports 100% for a positive amount with a missing or zero probability. Other probabilities are unchanged; missing values are omitted in JSON and `null` in compact rows. `meta.units` describes the units.

Both formats can include a separate top-level `nowcast` object when fresh radar data is available. Its `time` is the MET sample timestamp in Unix seconds, `precipitationRate` is the instantaneous rate in mm/h, and `precipitationAmount1hour` is the forecast amount in mm for the following 60 minutes. Missing measurements are omitted. At 05:58, a sample timestamped 06:00 covers 06:00–07:00. Do not add this rolling amount to the hourly forecast.

Weather conditions are interpreted server-side, including cloud overlays and heavy/high cloud variants. The `condition` values are:

- `clear`
- `fair`
- `partly cloudy 20`
- `partly cloudy 40`
- `partly cloudy 60`
- `partly cloudy 80`
- `cloudy`
- `heavy clouds`
- `high clouds`
- `light rain`
- `rain`
- `thunder`
- `snow`
- `hail`
- `fog`

In compact rows, heavy rain has its own `heavy rain` condition, including when the current condition comes from Nowcast. Thunder takes priority. JSON reports heavy rain as `rain`.

Both endpoints use this compact layout (zero-based):

| Index | Field |
| --- | --- |
| 0 | Unix timestamp in seconds |
| 1–3 | Sea temperature (°C), wave height (m), wave direction (°) |
| 4–6 | Air temperature (°C), wind speed (m/s), wind direction (°) |
| 7–8 | Weather condition, UV index |
| 9 | Cloud layers packed as `high * 65536 + medium * 256 + low` |
| 10 | Next-hour precipitation probability (%) |
| 11 | MET Locationforecast next-hour precipitation amount (mm) |
| 12 | Wind gust speed (m/s), using Nowcast for the current hour when available; `null` when unavailable upstream |

Cloud layer percentages are rounded to integers. A missing layer is encoded as `255`; if all three are missing, the field is `null`. Hourly precipitation probability, precipitation amount, and wind gust speed may be fractional; `null` means unavailable, distinct from `0`.

### `GET /radar`

Uses the same position and key rules as `/weather`. A full key may omit `lat` and `lon` to use the stored location. The endpoint is independent of `/sync`. Wake serializes the small OPeNDAP slices as requested by MET.

- `times`: nine Unix timestamps, in five-minute steps. The first three frames are observed; the next six are forecasts after the last observation. Both use MET's actual sample times, not the request time.
- `image`: a relative path to one 768×768 indexed PNG. Fetch it with GET, **without** an API key: Garmin's image proxy cannot supply custom headers. The random path is a bearer ticket for that image only. Keep it private. Wake caches the result by 1 km cell for up to five minutes. Tickets expire ten minutes after generation; the previous image remains available during a refresh.
- Outside coverage: HTTP 200 with `{"times":[],"image":""}`. Missing cells on a partially covered map are hatched. MET errors or an expired forecast window return HTTP 502.

Each 256×256 frame covers 128 km across, three across and three down in reading order. Pixel (128, 128) marks the requested grid cell. Wake smooths the 1 km grid into contours, retaining peaks of 2 mm/h and above. Color steps start at 0.05, 0.3, 1, 2, 4, 8 and 16 mm/h, from blue through cyan and green to yellow, coral and pink.

[MET Norway](https://www.met.no/en/free-meteorological-data/Licensing-and-crediting) provides the [observed Nordic radar composite](https://thredds.met.no/thredds/catalog/remotesensing/reflectivity-nordic/catalog.html) and [radar nowcasts](https://thredds.met.no/thredds/catalog/radarnowcasting/catalog.html) under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). Wake crops, smooths and colors the `lwe_precipitation_rate` grids and overlays [Natural Earth coastlines and lakes](radar/README.md).

### `POST /calendar`

Replaces the stored calendar snapshot. Requires a `full` API key. Batty Companion sends selected calendars and upcoming events for the next 7 days.

JSON body:

```json
{
  "syncedAt": "2026-06-02T20:00:00Z",
  "windowStart": "2026-06-02T20:00:00Z",
  "windowEnd": "2026-06-09T20:00:00Z",
  "calendars": [
    {
      "id": "device-calendar-id",
      "title": "Personal",
      "sourceTitle": "Google",
      "sourceType": "calDAV",
      "colorHex": "#34A853"
    }
  ],
  "events": [
    {
      "id": "event-id",
      "eventIdentifier": "event-id",
      "calendarItemIdentifier": "calendar-item-id",
      "calendarItemExternalIdentifier": "google-event-id",
      "calendarIdentifier": "device-calendar-id",
      "calendarTitle": "Personal",
      "sourceTitle": "Google",
      "title": "Dentist",
      "location": "Clinic",
      "notes": "Bring card",
      "url": "https://example.com/event",
      "startDate": "2026-06-03T09:00:00Z",
      "endDate": "2026-06-03T10:00:00Z",
      "timeZone": "Europe/Oslo",
      "isAllDay": false,
      "availability": "busy",
      "status": "confirmed",
      "organizer": null,
      "attendees": [],
      "alarms": [],
      "recurrenceRules": [],
      "lastModifiedDate": "2026-06-01T12:00:00Z",
      "creationDate": "2026-05-20T12:00:00Z"
    }
  ]
}
```

The service writes the posted snapshot to `calendar.json` in `dataDir` atomically. It replaces the previous snapshot instead of merging. Event identifiers, calendar identifiers, and external calendar item identifiers are included so an AI assistant can relate events to entries editable through tools such as `gog`.

### `POST /sync`

Returns the same weather response as `/weather` for the stored location and schedules configured cron commands for workout and wakeup events. Requires a `full` API key.

JSON body:

```json
{
  "lastWorkout": 1779020000,
  "awake": 1,
  "format": "json"
}
```

Fields:

- `lastWorkout` (int, optional): timestamp-like marker for the most recent workout. The value is treated as an opaque number and only compared to the last stored value. `0` or omitted is treated as "no workout" and is ignored.
- `awake` (optional): `1` when the user is awake, `0` when the user is asleep. The wakeup cron command runs the first time `awake=1` is received after the configured wakeup hour on a date.
- `format` (optional): `json` (default) or `compact`.
- `hours` (int, optional): `1`–`48` selects that many hours starting with the current hour in a compact response. Only available hourly rows are returned, with their original timestamps; gaps are not filled. Omit it or send `0` to use the 12-row default window. Values outside `0`–`48` are rejected; `null` is treated as omitted. This option does not change JSON responses or `/weather`.

`/weather` and `/sync` return an error when they need the stored location and none has been saved.

## API keys

There are two API key types:

- `weather`: can call `/weather` and `/radar` with supplied `lat` and `lon` coordinates.
- `full`: can call all endpoints, use the stored location, update the stored location, and run sync.

## Options file

The service reads configuration from a JSON file. Set the path with `WAKE_OPTIONS_PATH`. Defaults:

- Linux: `/etc/wake-service/options.json`
- macOS: `~/Library/Application Support/wake-service/options.json`

Example:

```json
{
  "userAgent": "Wake/1.0 (you@example.com)",
  "dataDir": "/var/wake-service",
  "apiKeys": [
    {
      "name": "public-weather",
      "key": "weather-key",
      "type": "weather"
    },
    {
      "name": "watch",
      "key": "full-key",
      "type": "full"
    }
  ],
  "cron": {
    "workout": {
      "command": "batty2 cron add --title \"Garmin activity\" --workspace roy --prompt {prompt} --model openai-codex/gpt-6.2-sol --thinking medium --delivery direct --in \"3m\"",
      "prompt": "The user has logged an activity with Garmin. Check Garmin stats and give feedback."
    },
    "wakeup": {
      "command": "batty2 cron add --title \"Morning report\" --workspace roy --prompt {prompt} --model openai-codex/gpt-6.2-sol --thinking medium --delivery direct --in \"3m\"",
      "prompt": "The user is awake. Check current context and help plan the day.",
      "hour": 4
    }
  }
}
```

Notes:

- `userAgent` is required. Identify the application and provide a contact email or website for MET.
- `apiKeys` is required and every key must have type `weather` or `full`.
- `dataDir` stores Wake's mutable data files: `location.json`, `calendar.json`, and `sync-state.json`. It defaults to the directory containing the options file.
- `cron.workout.command` and `cron.workout.prompt` are required.
- `cron.wakeup.command` and `cron.wakeup.prompt` are required.
- `cron.wakeup.hour` controls the earliest hour of the day that `awake=1` can trigger the wakeup cron command. It defaults to `4`.
- Cron commands are executed through `/bin/sh -c`.
- Wake replaces `{prompt}` in cron commands with the configured prompt, shell-escaped as a single argument.
- Any scheduling delay should be encoded directly in the cron command.
- `--delivery direct` displays the completed report unchanged in Batty's main thread without an assistant turn. Use `--delivery assistant` when the result needs interpretation.
- Cron commands use the Batty2 CLI installed by Batty2's `scripts/deploy.sh`. Its default state root is `/var/lib/batty2`; it sends authenticated requests to the running service without starting another scheduler.

## Build & Run

```bash
go build ./...
PORT=8080 ./wake-service
```

## Deployment

Deploy your own instance of this service to use it (I don't want your location data). Easily deployed to any server - your favourite AI agent can help you with this!

## AI usage

All code prompted with Codex & reviewed.
