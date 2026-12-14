package bench

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Arena groups rows by category. Read through the end of each group AFK
// uses, with a bounded number of requests and one deadline for the feed.
// Never publish the start of a group as if it were the whole board.
func (h HTTPFetcher) arenaPages(ctx context.Context, raw, feed string) ([]byte, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	type item struct {
		Index *int            `json:"row_idx"`
		Row   json.RawMessage `json:"row"`
	}
	var out []item
	seen, done := map[string]bool{}, map[string]bool{}
	date, previous := "", ""
	offset, total, size := 0, 0, 0
	for page := 0; page < 24; page++ {
		b, err := h.get(ctx, raw)
		if err != nil {
			return nil, err
		}
		size += len(b)
		if size > maxFeed {
			return nil, fmt.Errorf("leaderboard exceeds size limit")
		}
		var doc struct {
			Total int    `json:"num_rows_total"`
			Rows  []item `json:"rows"`
		}
		if json.Unmarshal(b, &doc) != nil || len(doc.Rows) == 0 {
			return nil, fmt.Errorf("empty or malformed leaderboard page")
		}
		if page == 0 {
			total = doc.Total
			if total <= 0 {
				return nil, fmt.Errorf("invalid leaderboard total")
			}
		}
		if doc.Total != total || offset+len(doc.Rows) > total {
			return nil, fmt.Errorf("leaderboard changed during sync")
		}
		for _, it := range doc.Rows {
			if it.Index == nil || *it.Index != offset {
				return nil, fmt.Errorf("unexpected leaderboard offset")
			}
			offset++
			var meta struct {
				Category string `json:"category"`
				Date     string `json:"leaderboard_publish_date"`
			}
			if json.Unmarshal(it.Row, &meta) != nil || meta.Category == "" {
				return nil, fmt.Errorf("invalid leaderboard category")
			}
			category := strings.ToLower(meta.Category)
			if category != previous {
				done[previous] = true
				previous = category
			}
			if category != "overall" && !(feed == FeedText && category == "coding") {
				continue
			}
			if done[category] || (date != "" && date != meta.Date) {
				return nil, fmt.Errorf("inconsistent leaderboard snapshot")
			}
			date = meta.Date
			seen[category] = true
			out = append(out, it)
		}
		if offset == total || (seen["overall"] && done["overall"] && (feed != FeedText || seen["coding"] && done["coding"])) {
			return json.Marshal(map[string]any{"rows": out})
		}
		q := u.Query()
		q.Set("offset", strconv.Itoa(offset))
		u.RawQuery = q.Encode()
		raw = u.String()
	}
	return nil, fmt.Errorf("leaderboard page limit reached")
}
