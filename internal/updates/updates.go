package updates

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	repo          = "hyvr-official/Aura"
	releaseURL    = "https://api.github.com/repos/" + repo + "/releases/latest"
	checkInterval = 6 * time.Hour
	checkTimeout  = 20 * time.Second
)

type Asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

type Release struct {
	Version     string
	Tag         string
	URL         string
	PublishedAt time.Time
	Assets      []Asset
}

var (
	current    string
	latest     atomic.Value
	checkedAt  atomic.Value
	installing atomic.Bool
	checkMu    sync.Mutex
	startOnce  sync.Once
	client     = &http.Client{Timeout: checkTimeout}
)

func Init(version string) {
	current = version
}

func Current() string {
	return current
}

func Latest() (Release, bool) {
	r, ok := latest.Load().(Release)
	return r, ok
}

func CheckedAt() time.Time {
	t, _ := checkedAt.Load().(time.Time)
	return t
}

func Installing() bool {
	return installing.Load()
}

func Available() string {
	r, ok := Latest()
	if !ok || !newer(r.Version, current) {
		return ""
	}
	return r.Version
}

func Start() {
	startOnce.Do(func() {
		go func() {
			run()
			ticker := time.NewTicker(checkInterval)
			defer ticker.Stop()
			for range ticker.C {
				run()
			}
		}()
	})
}

func run() {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	if err := Check(ctx); err != nil {
		log.Printf("update check: %v", err)
	}
}

func Check(ctx context.Context) error {
	checkMu.Lock()
	defer checkMu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releaseURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Aura")

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("github returned %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	var payload struct {
		TagName     string    `json:"tag_name"`
		HTMLURL     string    `json:"html_url"`
		PublishedAt time.Time `json:"published_at"`
		Assets      []Asset   `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return fmt.Errorf("decode release: %w", err)
	}
	if payload.TagName == "" {
		return fmt.Errorf("release has no tag")
	}

	latest.Store(Release{
		Version:     strings.TrimPrefix(payload.TagName, "v"),
		Tag:         payload.TagName,
		URL:         payload.HTMLURL,
		PublishedAt: payload.PublishedAt,
		Assets:      payload.Assets,
	})
	checkedAt.Store(time.Now())
	return nil
}

func newer(a, b string) bool {
	pa, pb := parts(a), parts(b)
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			return x > y
		}
	}
	return false
}

func parts(v string) []int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	var out []int
	for _, segment := range strings.Split(v, ".") {
		end := 0
		for end < len(segment) && segment[end] >= '0' && segment[end] <= '9' {
			end++
		}
		n, _ := strconv.Atoi(segment[:end])
		out = append(out, n)
	}
	return out
}
