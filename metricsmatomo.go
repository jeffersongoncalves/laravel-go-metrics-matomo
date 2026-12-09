// Package metricsmatomo is a Matomo Reporting API client for Laravel for Go, with its
// credentials stored in the database: visits summary, actions, referrers, locations, devices,
// events, goals and live data.
package metricsmatomo

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/httpclient"

	settings "github.com/jeffersongoncalves/laravel-go-settings"
)

// Report periods (Period enum of the PHP package).
const (
	PeriodDay   = "day"
	PeriodWeek  = "week"
	PeriodMonth = "month"
	PeriodYear  = "year"
	PeriodRange = "range"
)

// Settings is the metrics-matomo settings group. Empty strings fall back to the MATOMO_* env
// vars read by the [Package] (the PHP migration seeds them from there).
type Settings struct {
	APIToken string `json:"api_token"` // MATOMO_API_TOKEN
	SiteID   int64  `json:"site_id"`   // default site, MATOMO_SITE_ID, default 1
	BaseURL  string `json:"base_url"`  // your Matomo URL, MATOMO_BASE_URL
	Timezone string `json:"timezone"`  // MATOMO_TIMEZONE, default UTC
}

func (Settings) Group() string { return "metrics-matomo" }

func (Settings) Defaults() Settings { return Settings{SiteID: 1, Timezone: "UTC"} }

var (
	ErrMissingToken   = errors.New("Matomo API token is not configured. Set MATOMO_API_TOKEN or the api_token setting.")
	ErrMissingBaseURL = errors.New("Matomo base URL is not configured. Set MATOMO_BASE_URL or the base_url setting.")
	ErrInvalidToken   = errors.New("The provided Matomo API token is invalid.")        // HTTP 401
	ErrRateLimited    = errors.New("Matomo API rate limit exceeded. Try again later.") // HTTP 429
)

// ResponseError is any other non-2xx response.
type ResponseError struct {
	Status int
	Body   string
}

func (e *ResponseError) Error() string {
	return fmt.Sprintf("Matomo API error (%d): %s", e.Status, e.Body)
}

// APIError is a {"result": "error", "message": ...} payload.
type APIError struct{ Message string }

func (e *APIError) Error() string { return "Matomo API error: " + e.Message }

func object(value any) map[string]any { m, _ := value.(map[string]any); return m }

func number(data map[string]any, key string) float64 {
	switch v := data[key].(type) {
	case float64:
		return v
	case string:
		n, _ := strconv.ParseFloat(strings.TrimSuffix(v, "%"), 64)
		return n
	}
	return 0
}

func integer(data map[string]any, key string) int64 {
	if s, ok := data[key].(string); ok && strings.HasSuffix(s, "%") {
		return 0
	}
	return int64(number(data, key))
}

// VisitSummary is VisitsSummary.get.
type VisitSummary struct {
	NbVisits          int64
	NbUniqVisitors    int64
	NbActions         int64
	NbUsers           int64
	BounceCount       int64
	BounceRate        float64 // percentage, "45%" parsed to 45
	SumVisitLength    int64
	MaxActions        int64
	NbActionsPerVisit float64
	AvgTimeOnSite     float64
}

// SummaryFromValue reads a decoded VisitsSummary.get answer.
func SummaryFromValue(value any) VisitSummary {
	d := object(value)
	return VisitSummary{
		NbVisits:          integer(d, "nb_visits"),
		NbUniqVisitors:    integer(d, "nb_uniq_visitors"),
		NbActions:         integer(d, "nb_actions"),
		NbUsers:           integer(d, "nb_users"),
		BounceCount:       integer(d, "bounce_count"),
		BounceRate:        number(d, "bounce_rate"),
		SumVisitLength:    integer(d, "sum_visit_length"),
		MaxActions:        integer(d, "max_actions"),
		NbActionsPerVisit: number(d, "nb_actions_per_visit"),
		AvgTimeOnSite:     number(d, "avg_time_on_site"),
	}
}

// ReportRow is a report row; the other columns are kept in Extra.
type ReportRow struct {
	Label          string
	NbVisits       int64
	NbUniqVisitors int64
	NbActions      int64
	Extra          map[string]any
}

// RowFromValue reads one decoded report row.
func RowFromValue(value any) ReportRow {
	d := object(value)
	extra := maps.Clone(d)
	if extra == nil {
		extra = map[string]any{}
	}
	for _, key := range []string{"label", "nb_visits", "nb_uniq_visitors", "nb_actions"} {
		delete(extra, key)
	}
	label := ""
	switch v := d["label"].(type) {
	case string:
		label = v
	case nil:
	default:
		data, _ := json.Marshal(v)
		label = string(data)
	}
	return ReportRow{
		Label:          label,
		NbVisits:       integer(d, "nb_visits"),
		NbUniqVisitors: integer(d, "nb_uniq_visitors"),
		NbActions:      integer(d, "nb_actions"),
		Extra:          extra,
	}
}

// LiveCounter is Live.getCounters.
type LiveCounter struct {
	Visits          int64
	Actions         int64
	Visitors        int64
	VisitsConverted int64
}

// items returns the values of a JSON list, or of a JSON object in key order.
func items(value any) []any {
	switch v := value.(type) {
	case []any:
		return v
	case map[string]any:
		var out []any
		for _, key := range slices.Sorted(maps.Keys(v)) {
			out = append(out, v[key])
		}
		return out
	}
	return nil
}

// Param is one query parameter; order is kept.
type Param struct{ Key, Value string }

func set(params []Param, key, value string) []Param {
	params = slices.DeleteFunc(params, func(p Param) bool { return p.Key == key })
	return append(params, Param{key, value})
}

// ReportQuery is any Reporting API call.
type ReportQuery struct {
	method string
	siteID int64
	period string
	date   string
	params []Param
}

// NewQuery returns a query for module.method, e.g. NewQuery("Actions", "getPageUrls"), for
// today by day.
func NewQuery(module, method string) *ReportQuery {
	return &ReportQuery{method: module + "." + method, period: PeriodDay, date: "today"}
}

func (q *ReportQuery) Site(siteID int64) *ReportQuery { q.siteID = siteID; return q }

// Period sets one of the Period constants.
func (q *ReportQuery) Period(period string) *ReportQuery { q.period = period; return q }

// Date sets today, yesterday, last7 or Y-m-d.
func (q *ReportQuery) Date(date string) *ReportQuery { q.date = date; return q }

// DateRange sets the range period from from to to (Y-m-d).
func (q *ReportQuery) DateRange(from, to string) *ReportQuery {
	q.period, q.date = PeriodRange, from+","+to
	return q
}

// Param sets any extra parameter.
func (q *ReportQuery) Param(key, value string) *ReportQuery {
	q.params = set(q.params, key, value)
	return q
}

func (q *ReportQuery) Segment(segment string) *ReportQuery { return q.Param("segment", segment) }
func (q *ReportQuery) Limit(limit int) *ReportQuery {
	return q.Param("filter_limit", strconv.Itoa(limit))
}
func (q *ReportQuery) SortBy(column, order string) *ReportQuery {
	return q.Param("filter_sort_column", column).Param("filter_sort_order", order)
}
func (q *ReportQuery) Language(language string) *ReportQuery { return q.Param("language", language) }
func (q *ReportQuery) Expanded() *ReportQuery                { return q.Param("expanded", "1") }
func (q *ReportQuery) Flat() *ReportQuery                    { return q.Param("flat", "1") }
func (q *ReportQuery) Label(label string) *ReportQuery       { return q.Param("label", label) }
func (q *ReportQuery) ShowColumns(columns ...string) *ReportQuery {
	return q.Param("showColumns", strings.Join(columns, ","))
}
func (q *ReportQuery) HideColumns(columns ...string) *ReportQuery {
	return q.Param("hideColumns", strings.Join(columns, ","))
}

// Method is the API method, e.g. Actions.getPageUrls.
func (q *ReportQuery) Method() string { return q.method }

// Params are the query parameters, with defaultSite when no site was set.
func (q *ReportQuery) Params(defaultSite int64) []Param {
	site := q.siteID
	if site == 0 {
		site = defaultSite
	}
	return append([]Param{{"idSite", strconv.FormatInt(site, 10)}, {"period", q.period}, {"date", q.date}}, q.params...)
}

// Package reads the MATOMO_* env vars, the fallback for empty settings.
type Package struct{ env Settings }

// New returns the package: add it to laravel.Options.Packages, next to settings.New().
func New() *Package { return &Package{} }

// Register reads MATOMO_API_TOKEN, MATOMO_SITE_ID, MATOMO_BASE_URL and MATOMO_TIMEZONE.
func (p *Package) Register(app *laravel.Registrar) error {
	env := app.Env()
	defaults := Settings{}.Defaults()
	p.env = Settings{
		APIToken: env.String("MATOMO_API_TOKEN", ""),
		SiteID:   int64(env.Int("MATOMO_SITE_ID", int(defaults.SiteID))),
		BaseURL:  env.String("MATOMO_BASE_URL", ""),
		Timezone: env.String("MATOMO_TIMEZONE", defaults.Timezone),
	}
	app.Services(p)
	return nil
}

// Matomo is the Reporting API client.
type Matomo struct{ settings Settings }

// WithSettings returns a client for s (for use without the database).
func WithSettings(s Settings) *Matomo { return &Matomo{settings: s} }

// FromSettings returns a client from the stored settings, empty strings filled from the
// MATOMO_* env vars. The [Package] must be registered.
func FromSettings(ctx context.Context) (*Matomo, error) {
	s, err := settings.Get[Settings](ctx)
	if err != nil {
		return nil, err
	}
	env := laravel.ServicesOf[*Package](ctx).env
	for _, f := range []struct{ value, fallback *string }{
		{&s.APIToken, &env.APIToken}, {&s.BaseURL, &env.BaseURL}, {&s.Timezone, &env.Timezone},
	} {
		if *f.value == "" {
			*f.value = *f.fallback
		}
	}
	return WithSettings(s), nil
}

// Settings returns the client's settings.
func (m *Matomo) Settings() Settings { return m.settings }

// Request is a raw call to index.php?module=API&method=...&format=json; params override the
// defaults.
func (m *Matomo) Request(ctx context.Context, method string, params []Param) (any, error) {
	if m.settings.APIToken == "" {
		return nil, ErrMissingToken
	}
	if m.settings.BaseURL == "" {
		return nil, ErrMissingBaseURL
	}
	query := []Param{{"module", "API"}, {"method", method}, {"format", "json"}, {"token_auth", m.settings.APIToken}}
	for _, p := range params {
		query = set(query, p.Key, p.Value)
	}
	pairs := make([]string, len(query))
	for i, p := range query {
		pairs[i] = url.QueryEscape(p.Key) + "=" + url.QueryEscape(p.Value)
	}
	// ponytail: query built by hand, url.Values would sort the keys.
	res, err := httpclient.AcceptJSON().Get(ctx, strings.TrimRight(m.settings.BaseURL, "/")+"/index.php?"+strings.Join(pairs, "&"))
	if err != nil {
		return nil, fmt.Errorf("Matomo request failed: %w", err)
	}
	switch {
	case res.Status == http.StatusUnauthorized:
		return nil, ErrInvalidToken
	case res.Status == http.StatusTooManyRequests:
		return nil, ErrRateLimited
	case res.Failed():
		return nil, &ResponseError{Status: res.Status, Body: res.Text()}
	}
	var data any
	_ = json.Unmarshal(res.Body, &data)
	if d := object(data); d != nil && d["result"] == "error" {
		message, ok := d["message"].(string)
		if !ok {
			message = "Unknown API error"
		}
		return nil, &APIError{Message: message}
	}
	return data, nil
}

func (m *Matomo) base(period, date string, siteID int64) []Param {
	return NewQuery("", "").Period(period).Date(date).Params(cmp.Or(siteID, m.settings.SiteID))
}

// Rows runs module.method and reads its rows. limit 0 = no filter_limit, siteID 0 = the
// site_id setting.
func (m *Matomo) Rows(ctx context.Context, module, method, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	params := m.base(period, date, siteID)
	if limit > 0 {
		params = append(params, Param{"filter_limit", strconv.Itoa(limit)})
	}
	data, err := m.Request(ctx, module+"."+method, params)
	if err != nil {
		return nil, err
	}
	var rows []ReportRow
	for _, item := range items(data) {
		rows = append(rows, RowFromValue(item))
	}
	return rows, nil
}

// VisitsSummary is VisitsSummary.get.
func (m *Matomo) VisitsSummary(ctx context.Context, period, date string, siteID int64) (VisitSummary, error) {
	data, err := m.Request(ctx, "VisitsSummary.get", m.base(period, date, siteID))
	if err != nil {
		return VisitSummary{}, err
	}
	return SummaryFromValue(data), nil
}

// Reports: (ctx, period, date, limit, siteID), limit 0 = none, siteID 0 = the setting.

func (m *Matomo) PageURLs(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "Actions", "getPageUrls", period, date, limit, siteID)
}
func (m *Matomo) PageTitles(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "Actions", "getPageTitles", period, date, limit, siteID)
}
func (m *Matomo) EntryPages(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "Actions", "getEntryPageUrls", period, date, limit, siteID)
}
func (m *Matomo) ExitPages(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "Actions", "getExitPageUrls", period, date, limit, siteID)
}
func (m *Matomo) Downloads(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "Actions", "getDownloads", period, date, limit, siteID)
}
func (m *Matomo) Outlinks(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "Actions", "getOutlinks", period, date, limit, siteID)
}
func (m *Matomo) SiteSearchKeywords(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "Actions", "getSiteSearchKeywords", period, date, limit, siteID)
}
func (m *Matomo) ReferrerTypes(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "Referrers", "getReferrerType", period, date, limit, siteID)
}
func (m *Matomo) SearchEngines(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "Referrers", "getSearchEngines", period, date, limit, siteID)
}
func (m *Matomo) Keywords(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "Referrers", "getKeywords", period, date, limit, siteID)
}
func (m *Matomo) Websites(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "Referrers", "getWebsites", period, date, limit, siteID)
}
func (m *Matomo) Socials(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "Referrers", "getSocials", period, date, limit, siteID)
}
func (m *Matomo) Campaigns(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "Referrers", "getCampaigns", period, date, limit, siteID)
}
func (m *Matomo) Countries(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "UserCountry", "getCountry", period, date, limit, siteID)
}
func (m *Matomo) Cities(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "UserCountry", "getCity", period, date, limit, siteID)
}
func (m *Matomo) Regions(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "UserCountry", "getRegion", period, date, limit, siteID)
}
func (m *Matomo) Continents(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "UserCountry", "getContinent", period, date, limit, siteID)
}
func (m *Matomo) DeviceTypes(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "DevicesDetection", "getType", period, date, limit, siteID)
}
func (m *Matomo) Browsers(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "DevicesDetection", "getBrowsers", period, date, limit, siteID)
}
func (m *Matomo) OSFamilies(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "DevicesDetection", "getOsFamilies", period, date, limit, siteID)
}
func (m *Matomo) Resolutions(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "Resolution", "getResolution", period, date, limit, siteID)
}
func (m *Matomo) EventCategories(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "Events", "getCategory", period, date, limit, siteID)
}
func (m *Matomo) EventActions(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "Events", "getAction", period, date, limit, siteID)
}
func (m *Matomo) EventNames(ctx context.Context, period, date string, limit int, siteID int64) ([]ReportRow, error) {
	return m.Rows(ctx, "Events", "getName", period, date, limit, siteID)
}

// Goals is Goals.get (raw).
func (m *Matomo) Goals(ctx context.Context, period, date string, siteID int64) (any, error) {
	return m.Request(ctx, "Goals.get", m.base(period, date, siteID))
}

// Goal is Goals.get for one goal (raw).
func (m *Matomo) Goal(ctx context.Context, goalID int64, period, date string, siteID int64) (any, error) {
	return m.Request(ctx, "Goals.get", append(m.base(period, date, siteID), Param{"idGoal", strconv.FormatInt(goalID, 10)}))
}

// LiveCounters is Live.getCounters.
func (m *Matomo) LiveCounters(ctx context.Context, lastMinutes int, siteID int64) (LiveCounter, error) {
	params := []Param{{"idSite", strconv.FormatInt(cmp.Or(siteID, m.settings.SiteID), 10)}, {"lastMinutes", strconv.Itoa(lastMinutes)}}
	data, err := m.Request(ctx, "Live.getCounters", params)
	if err != nil {
		return LiveCounter{}, err
	}
	var row map[string]any
	if l, ok := data.([]any); ok && len(l) > 0 {
		row = object(l[0])
	}
	return LiveCounter{
		Visits:          integer(row, "visits"),
		Actions:         integer(row, "actions"),
		Visitors:        integer(row, "visitors"),
		VisitsConverted: integer(row, "visitsConverted"),
	}, nil
}

// LiveVisitors is Live.getLastVisitsDetails for today.
func (m *Matomo) LiveVisitors(ctx context.Context, count int, siteID int64) ([]any, error) {
	params := append(m.base(PeriodDay, "today", siteID), Param{"filter_limit", strconv.Itoa(count)})
	data, err := m.Request(ctx, "Live.getLastVisitsDetails", params)
	if err != nil {
		return nil, err
	}
	return items(data), nil
}

// Query returns a new [ReportQuery].
func (m *Matomo) Query(module, method string) *ReportQuery { return NewQuery(module, method) }

// Report runs a [ReportQuery] (raw).
func (m *Matomo) Report(ctx context.Context, query *ReportQuery) (any, error) {
	return m.Request(ctx, query.Method(), query.Params(m.settings.SiteID))
}
