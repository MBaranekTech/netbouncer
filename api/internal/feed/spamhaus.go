// Package feed downloads external blocklist feeds and hands the parsed
// snapshots to the service layer (which stays the single writer to
// ClickHouse). Only the Spamhaus DROP feed is implemented; its ranges land in
// the blocked_ranges table under source "spamhaus_drop".
//
// Spamhaus terms (https://www.spamhaus.org/drop/terms/): free including
// commercial use, credit required, do NOT fetch more often than once per hour.
// The CronJob schedule owns the cadence; minFetchInterval here is only an
// anti-hammering backstop.
package feed

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/acme/netbouncer/api/internal/model"
)

// SpamhausDrop is the feed name used in API paths, metrics labels and logs.
const SpamhausDrop = "spamhaus_drop"

// Response limits. The real DROP feeds are ~100 KB / ~1800 records combined;
// these caps exist so a compromised, MITM'd or misconfigured upstream cannot
// OOM the process (which also runs the reconciler) by streaming forever.
const (
	maxFeedBytes   = 10 << 20 // 10 MiB per feed file
	maxFeedRecords = 200_000
)

// ErrFeedFetch marks a failure to obtain a usable feed document (network,
// HTTP status, parse, limits) as opposed to a failure to apply it.
var ErrFeedFetch = errors.New("feed fetch failed")

// record is one NDJSON line of drop_v4.json / drop_v6.json.
// Data lines: {"cidr":"1.10.16.0/20","sblid":"SBL256894","rir":"apnic"}
// The last line is metadata: {"type":"metadata","timestamp":...,"records":N,...}
type record struct {
	Type      string `json:"type,omitempty"`
	CIDR      string `json:"cidr,omitempty"`
	SBLID     string `json:"sblid,omitempty"`
	RIR       string `json:"rir,omitempty"`
	Records   int    `json:"records,omitempty"`
	Copyright string `json:"copyright,omitempty"`
}

// parseDrop reads one DROP NDJSON document and returns the desired ranges plus
// the feed copyright line. A partial document must never be mistaken for "the
// feed delisted everything", so the trailing metadata record is MANDATORY and
// its record count must match: that is the only way to detect a download cut
// cleanly at a line boundary (which yields no scanner error and no bad JSON).
func parseDrop(r io.Reader) ([]model.RangeUpsert, string, error) {
	var (
		out       []model.RangeUpsert
		copyright string
		meta      *record
	)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec record
		if err := json.Unmarshal(line, &rec); err != nil {
			return nil, "", fmt.Errorf("malformed feed line: %w", err)
		}
		if rec.Type == "metadata" {
			m := rec
			meta = &m
			copyright = rec.Copyright
			continue
		}
		if rec.CIDR == "" {
			return nil, "", fmt.Errorf("feed line without cidr: %s", line)
		}
		if len(out) >= maxFeedRecords {
			return nil, "", fmt.Errorf("feed exceeds %d records", maxFeedRecords)
		}
		reason := map[string]any{}
		if rec.SBLID != "" {
			reason["sblid"] = rec.SBLID
		}
		if rec.RIR != "" {
			reason["rir"] = rec.RIR
		}
		out = append(out, model.RangeUpsert{CIDR: rec.CIDR, Reason: reason})
	}
	if err := sc.Err(); err != nil {
		return nil, "", err
	}
	if len(out) == 0 {
		return nil, "", fmt.Errorf("feed contains no ranges")
	}
	if meta == nil {
		return nil, "", fmt.Errorf("feed has no metadata record (truncated download?)")
	}
	if meta.Records != len(out) {
		return nil, "", fmt.Errorf("feed metadata announces %d records, parsed %d (truncated download?)", meta.Records, len(out))
	}
	return out, copyright, nil
}

// Client fetches the Spamhaus DROP v4 + v6 feeds.
type Client struct {
	http  *http.Client
	v4URL string
	v6URL string
}

// NewClient builds a Client for the two DROP feed URLs. Redirects are refused:
// the feed URLs are fixed and following them would let a hijacked upstream
// steer these requests at arbitrary hosts (including cluster-internal ones)
// whose response would be parsed as a blocklist.
func NewClient(httpClient *http.Client, v4URL, v6URL string) *Client {
	c := *httpClient
	c.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		return fmt.Errorf("refusing redirect to %s", req.URL.Redacted())
	}
	return &Client{http: &c, v4URL: v4URL, v6URL: v6URL}
}

// Fetch downloads and parses both feeds and returns the combined desired
// ranges plus the feed copyright (Spamhaus requires the credit to stay with
// the data). Either feed failing fails the whole fetch — a partial snapshot
// would delist every range of the missing family.
func (c *Client) Fetch(ctx context.Context) ([]model.RangeUpsert, string, error) {
	var (
		all       []model.RangeUpsert
		copyright string
	)
	for _, url := range []string{c.v4URL, c.v6URL} {
		items, cr, err := c.fetchOne(ctx, url)
		if err != nil {
			return nil, "", fmt.Errorf("%w: %s: %v", ErrFeedFetch, url, err)
		}
		all = append(all, items...)
		if cr != "" {
			copyright = cr
		}
	}
	return all, copyright, nil
}

func (c *Client) fetchOne(ctx context.Context, url string) ([]model.RangeUpsert, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "netbouncer-api")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	// Cap the body: an endless response would otherwise OOM the process. One
	// byte over the limit is read on purpose so the cut is detectable — and a
	// body cut at maxFeedBytes loses the trailing metadata record, which
	// parseDrop rejects.
	return parseDrop(io.LimitReader(resp.Body, maxFeedBytes+1))
}
