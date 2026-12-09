package metricsmatomo_test

import (
	"errors"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"

	settings "github.com/jeffersongoncalves/laravel-go-settings"

	m "github.com/jeffersongoncalves/laravel-go-metrics-matomo"
)

func newApp(t *testing.T) (*laraveltest.Client, *httpclienttest.Fake) {
	t.Helper()
	client := laraveltest.New(t, laravel.Options{
		Drivers:  []db.Driver{sqlite.Driver},
		Packages: []laravel.Package{settings.New(), m.New()},
	}, laraveltest.Env(map[string]string{
		"DATABASE_URL":     "sqlite::memory:",
		"MATOMO_API_TOKEN": "env-token",
		"MATOMO_BASE_URL":  "https://env.example.com",
	}), laraveltest.RefreshDatabase)
	return client, httpclienttest.New(client)
}

func matomo() *m.Matomo {
	return m.WithSettings(m.Settings{APIToken: "token", SiteID: 3, BaseURL: "https://stats.acme.io/", Timezone: "UTC"})
}

func TestBuildsTheReportParams(t *testing.T) {
	query := m.NewQuery("Actions", "getPageUrls").
		DateRange("2026-01-01", "2026-01-31").
		Limit(5).
		SortBy("nb_visits", "desc").
		Flat().
		ShowColumns("nb_visits", "nb_hits")
	if query.Method() != "Actions.getPageUrls" {
		t.Errorf("method = %s", query.Method())
	}
	got := map[string]string{}
	for _, p := range query.Params(3) {
		got[p.Key] = p.Value
	}
	want := map[string]string{
		"idSite": "3", "period": "range", "date": "2026-01-01,2026-01-31", "filter_limit": "5",
		"filter_sort_order": "desc", "flat": "1", "showColumns": "nb_visits,nb_hits",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestParsesSummaryRowsAndCounters(t *testing.T) {
	client, fake := newApp(t)
	ctx := client.Context()
	fake.Respond("*VisitsSummary.get*", httpclienttest.JSON(map[string]any{"nb_visits": 10, "nb_uniq_visitors": "8", "bounce_rate": "45%", "avg_time_on_site": 61})).
		Respond("*Actions.getPageUrls*", httpclienttest.JSON([]any{map[string]any{"label": "/blog", "nb_visits": 3, "nb_hits": 7}})).
		Respond("*Live.getCounters*", httpclienttest.JSON([]any{map[string]any{"visits": 4, "actions": "9", "visitors": 2, "visitsConverted": 1}}))

	summary, err := matomo().VisitsSummary(ctx, m.PeriodMonth, "today", 0)
	if err != nil || summary.NbVisits != 10 || summary.NbUniqVisitors != 8 || summary.BounceRate != 45 {
		t.Fatalf("summary = %+v, %v", summary, err)
	}

	rows, err := matomo().PageURLs(ctx, m.PeriodDay, "today", 10, 0)
	if err != nil || len(rows) != 1 || rows[0].Label != "/blog" || rows[0].NbVisits != 3 || rows[0].Extra["nb_hits"] != 7.0 {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	url := fake.Sent()[1].URL
	if !strings.HasPrefix(url, "https://stats.acme.io/index.php?module=API&method=Actions.getPageUrls") ||
		!strings.Contains(url, "token_auth=token") || !strings.Contains(url, "idSite=3") || !strings.Contains(url, "filter_limit=10") {
		t.Errorf("url = %s", url)
	}

	counters, err := matomo().LiveCounters(ctx, 30, 0)
	if err != nil || counters.Actions != 9 || counters.VisitsConverted != 1 {
		t.Errorf("counters = %+v, %v", counters, err)
	}
}

func TestReportsErrors(t *testing.T) {
	client, fake := newApp(t)
	ctx := client.Context()
	fake.Respond("*Foo.bar*", httpclienttest.JSON(map[string]any{"result": "error", "message": "Unknown method"})).
		Respond("*", httpclienttest.JSON(map[string]any{}).WithStatus(401))

	if _, err := matomo().Report(ctx, m.NewQuery("Foo", "bar")); err == nil || err.Error() != "Matomo API error: Unknown method" {
		t.Errorf("report = %v", err)
	}
	if _, err := matomo().Goals(ctx, m.PeriodDay, "today", 0); !errors.Is(err, m.ErrInvalidToken) {
		t.Errorf("goals = %v", err)
	}
	if _, err := m.WithSettings(m.Settings{}).Goals(ctx, m.PeriodDay, "today", 0); !errors.Is(err, m.ErrMissingToken) {
		t.Errorf("no token = %v", err)
	}
}

func TestFromSettingsFallsBackToEnv(t *testing.T) {
	client, _ := newApp(t)
	ctx := client.Context()
	if err := settings.Save(ctx, m.Settings{APIToken: "stored", SiteID: 7}); err != nil {
		t.Fatal(err)
	}
	api, err := m.FromSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := api.Settings(); got != (m.Settings{APIToken: "stored", SiteID: 7, BaseURL: "https://env.example.com", Timezone: "UTC"}) {
		t.Errorf("settings = %+v", got)
	}
}
