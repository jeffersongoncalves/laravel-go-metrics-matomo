![Laravel Go Metrics Matomo](banners/laravel-go-metrics-matomo.png)

# Laravel Go Metrics Matomo

[![Release](https://img.shields.io/github/v/release/jeffersongoncalves/laravel-go-metrics-matomo?style=flat-square)](https://github.com/jeffersongoncalves/laravel-go-metrics-matomo/releases)
[![Tests](https://img.shields.io/github/actions/workflow/status/jeffersongoncalves/laravel-go-metrics-matomo/tests.yml?branch=main&label=tests&style=flat-square)](https://github.com/jeffersongoncalves/laravel-go-metrics-matomo/actions/workflows/tests.yml)
[![License](https://img.shields.io/github/license/jeffersongoncalves/laravel-go-metrics-matomo?style=flat-square)](LICENSE.md)

[Matomo](https://matomo.org) Reporting API client for [Laravel for Go](https://go.laravel.com). Fetch visit summaries, pages, referrers, locations, devices, events, goals and live visitors, or run any Reporting API method. Works with Matomo Cloud and self-hosted Matomo.

The credentials are stored in the database with [laravel-go-settings](https://github.com/jeffersongoncalves/laravel-go-settings), in the same rows as the PHP package (group `metrics-matomo`).

Go port of [jeffersongoncalves/laravel-metrics-matomo](https://github.com/jeffersongoncalves/laravel-metrics-matomo). Where the PHP package returns `null`/`[]` on failure, every call here returns an `error` (see [Errors](#errors)).

> Laravel for Go is in beta (0.x). This module follows it and may break with it until 1.0.

> Looking for the tracking code instead? Use [laravel-go-matomo](https://github.com/jeffersongoncalves/laravel-go-matomo).

## Installation

```bash
go get github.com/jeffersongoncalves/laravel-go-metrics-matomo
```

```go
import (
	metricsmatomo "github.com/jeffersongoncalves/laravel-go-metrics-matomo"
	settings "github.com/jeffersongoncalves/laravel-go-settings"
)

laravel.Options{
	Packages: []laravel.Package{settings.New(), metricsmatomo.New()},
}
```

## Configuration

| Setting | Env fallback | Default |
|---|---|---|
| `api_token` | `MATOMO_API_TOKEN` | |
| `site_id` | `MATOMO_SITE_ID` | `1` |
| `base_url` | `MATOMO_BASE_URL` | |
| `timezone` | `MATOMO_TIMEZONE` | `UTC` |

An empty string setting uses its env var, like the PHP settings migration that seeds them from `.env`. Change them with `settings.Save(ctx, metricsmatomo.Settings{...})`.

## Usage

```go
matomo, err := metricsmatomo.FromSettings(r)

summary, err := matomo.VisitsSummary(r, metricsmatomo.PeriodMonth, "today", 0)
summary.NbVisits; summary.BounceRate

pages, err := matomo.PageURLs(r, metricsmatomo.PeriodDay, "yesterday", 10, 0) // []ReportRow
pages[0].Label; pages[0].NbVisits; pages[0].Extra["nb_hits"]

counters, err := matomo.LiveCounters(r, 30, 0)

// any Reporting API method
query := matomo.Query("Actions", "getPageUrls").
	DateRange("2026-01-01", "2026-01-31").
	Segment("deviceType==smartphone").
	SortBy("nb_visits", "desc").
	Flat().
	Limit(20)
raw, err := matomo.Report(r, query)
```

Reports (`ctx, period, date, limit, siteID`): `PageURLs`, `PageTitles`, `EntryPages`, `ExitPages`, `Downloads`, `Outlinks`, `SiteSearchKeywords`, `ReferrerTypes`, `SearchEngines`, `Keywords`, `Websites`, `Socials`, `Campaigns`, `Countries`, `Cities`, `Regions`, `Continents`, `DeviceTypes`, `Browsers`, `OSFamilies`, `Resolutions`, `EventCategories`, `EventActions`, `EventNames` (or `Rows` for any module/method). Plus `Goals`, `Goal`, `LiveCounters`, `LiveVisitors` and the raw `Request`. A `limit` of 0 sends no `filter_limit`; a `siteID` of 0 uses the `site_id` setting. Without the database, `metricsmatomo.WithSettings(metricsmatomo.Settings{...})`.

## Errors

`ErrMissingToken`, `ErrMissingBaseURL`, `ErrInvalidToken` (401), `ErrRateLimited` (429), `*ResponseError{Status, Body}` (other non-2xx), `*APIError{Message}` (a `"result": "error"` payload), and transport failures wrapped as `Matomo request failed: ...`.

## Testing

```bash
go test ./...
```

## License

The MIT License (MIT). See [LICENSE](LICENSE.md).
