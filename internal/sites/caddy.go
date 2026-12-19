package sites

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

const maxConfigBytes = 4 << 20

type Site struct {
	Hostname           string
	OriginalHostname   string
	Wildcard           bool
	Scheme             string
	Kind               string
	Upstreams          []string
	ServiceName        string
	ServiceSource      string
	ServiceLabel       string
	HTTPStatus         int
	ResponseMS         int64
	Reachability       string
	ReachabilityDetail string
	TLS                *TLSInfo
	LastChecked        time.Time
	ConfigWarnings     []string
}

type TLSInfo struct {
	Issuer       string
	ExpiresAt    time.Time
	DaysToExpiry int
}

type ConfigResult struct {
	Sites    []Site
	Source   string
	Warnings []string
}

func (s Site) KindLabel() string {
	switch s.Kind {
	case "reverse_proxy":
		return "Reverse proxy"
	case "static":
		return "Static"
	case "redirect":
		return "Redirect"
	case "mixed":
		return "Mixed"
	}
	return "Unknown"
}

func (s Site) KindClass() string {
	switch s.Kind {
	case "reverse_proxy":
		return "primary"
	case "static":
		return "secondary"
	case "redirect":
		return "info"
	case "mixed":
		return "warning"
	}
	return "danger"
}

func (s Site) ReachabilityLabel() string {
	switch s.Reachability {
	case "online":
		return "Online"
	case "offline":
		return "Offline"
	case "timeout":
		return "Timeout"
	case "tls_error":
		return "TLS error"
	}
	return "Unknown"
}

func (s Site) ReachabilityClass() string {
	switch s.Reachability {
	case "online":
		return "success"
	case "offline":
		return "danger"
	case "timeout":
		return "warning"
	case "tls_error":
		return "danger"
	}
	return "secondary"
}

func (s Site) Online() bool {
	return s.Reachability == "online"
}

func (s Site) Linked() bool {
	return s.ServiceName != ""
}

func (s Site) ServiceSourceLabel() string {
	switch s.ServiceSource {
	case "manual":
		return "Manual"
	case "inferred":
		return "Inferred"
	}
	return ""
}

func (s Site) HTTPClass() string {
	switch {
	case s.HTTPStatus >= 200 && s.HTTPStatus < 300:
		return "success"
	case s.HTTPStatus >= 300 && s.HTTPStatus < 400:
		return "info"
	case s.HTTPStatus >= 400 && s.HTTPStatus < 500:
		return "warning"
	}
	return "danger"
}

func (s Site) TLSClass() string {
	if s.TLS == nil {
		return "text-body-secondary"
	}
	if s.TLS.DaysToExpiry < 0 {
		return "text-danger"
	}
	if s.TLS.DaysToExpiry <= 14 {
		return "text-warning"
	}
	return "text-body-secondary"
}

func (s Site) TLSStatusLabel() string {
	if s.TLS == nil {
		return ""
	}
	if s.TLS.DaysToExpiry < 0 {
		return "Expired"
	}
	return fmt.Sprintf("%d days left", s.TLS.DaysToExpiry)
}

func (s Site) OpenURL() string {
	scheme := s.Scheme
	if scheme != "http" {
		scheme = "https"
	}
	return scheme + "://" + s.Hostname
}

type caddyRoute struct {
	Match  []caddyMatcher `json:"match"`
	Handle []caddyHandler `json:"handle"`
}

type caddyMatcher struct {
	Host []string `json:"host"`
}

type caddyHandler struct {
	Handler    string          `json:"handler"`
	Upstreams  []caddyUpstream `json:"upstreams"`
	Routes     []caddyRoute    `json:"routes"`
	StatusCode int             `json:"status_code"`
	Location   string          `json:"location"`
	To         string          `json:"to"`
	Headers    json.RawMessage `json:"headers"`
}

type caddyUpstream struct {
	Dial string `json:"dial"`
}

type caddyConfig struct {
	Apps struct {
		HTTP struct {
			Servers map[string]struct {
				Listen []string     `json:"listen"`
				Routes []caddyRoute `json:"routes"`
			} `json:"servers"`
		} `json:"http"`
	} `json:"apps"`
}

type routeEvent struct {
	kind     string
	upstream []string
	redirect string
}

type siteAcc struct {
	site      Site
	originals map[string]bool
	events    []routeEvent
	warnings  map[string]bool
	scheme    string
}

func envDefault(key, def string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return def
	}
	return value
}

func LoadCaddyConfig() (ConfigResult, error) {
	var problems []string
	data, adminErr := fetchAdminConfig()
	if adminErr == nil {
		sites, warnings, parseErr := ParseCaddyConfig(data)
		if parseErr == nil {
			return ConfigResult{Sites: sites, Source: "Caddy Admin API", Warnings: warnings}, nil
		}
		adminErr = fmt.Errorf("invalid response: %w", parseErr)
	}
	problems = append(problems, "Admin API: "+adminErr.Error())

	data, adaptErr := fetchAdaptedConfig()
	if adaptErr == nil {
		sites, warnings, parseErr := ParseCaddyConfig(data)
		if parseErr == nil {
			warnings = append([]string{"Live Admin API was unavailable; using caddy adapt fallback."}, warnings...)
			return ConfigResult{Sites: sites, Source: "caddy adapt", Warnings: warnings}, nil
		}
		adaptErr = fmt.Errorf("invalid response: %w", parseErr)
	}
	problems = append(problems, "caddy adapt: "+adaptErr.Error())

	return ConfigResult{}, errors.New("Caddy config is unavailable (" + strings.Join(problems, "; ") + ")")
}

func fetchAdminConfig() ([]byte, error) {
	rawURL := envDefault("AURA_CADDY_ADMIN_URL", "http://127.0.0.1:2019/config/")
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid admin URL: %v", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, errors.New("admin URL must use http or https")
	}
	if !isLoopbackHost(parsed.Hostname()) {
		return nil, errors.New("admin URL must use a loopback address")
	}
	transport := &http.Transport{
		Proxy:                 nil,
		TLSHandshakeTimeout:   3 * time.Second,
		ResponseHeaderTimeout: 3 * time.Second,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 3 * time.Second, Transport: transport}
	req, err := http.NewRequest(http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("admin API returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxConfigBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxConfigBytes {
		return nil, errors.New("config response is too large")
	}
	return data, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (w *limitedBuffer) Write(p []byte) (int, error) {
	if w.buf.Len() >= w.limit {
		w.overflow = true
		return len(p), nil
	}
	remaining := w.limit - w.buf.Len()
	if len(p) > remaining {
		w.overflow = true
		p = p[:remaining]
	}
	w.buf.Write(p)
	return len(p), nil
}

func (w *limitedBuffer) String() string {
	return w.buf.String()
}

func fetchAdaptedConfig() ([]byte, error) {
	bin := envDefault("AURA_CADDY_BIN", "caddy")
	path, err := exec.LookPath(bin)
	if err != nil {
		return nil, fmt.Errorf("caddy binary not found: %s", bin)
	}
	caddyfile := strings.TrimSpace(os.Getenv("AURA_CADDYFILE"))
	if caddyfile == "" {
		if info, err := os.Stat("/etc/caddy/Caddyfile"); err == nil && info.Mode().IsRegular() {
			caddyfile = "/etc/caddy/Caddyfile"
		}
	}
	if caddyfile == "" {
		return nil, errors.New("Caddyfile path is not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "adapt", "--config", caddyfile, "--adapter", "caddyfile")
	stdout := &limitedBuffer{limit: maxConfigBytes}
	stderr := &limitedBuffer{limit: 16 << 10}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message != "" {
			return nil, fmt.Errorf("%v: %s", err, message)
		}
		return nil, err
	}
	if stdout.overflow {
		return nil, errors.New("adapted config is too large")
	}
	return stdout.buf.Bytes(), nil
}

func ParseCaddyConfig(data []byte) ([]Site, []string, error) {
	var raw caddyConfig
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, nil, err
	}
	accs := map[string]*siteAcc{}
	var warnings []string
	seenWarnings := map[string]bool{}
	addWarning := func(message string) {
		if seenWarnings[message] {
			return
		}
		seenWarnings[message] = true
		warnings = append(warnings, message)
	}
	names := make([]string, 0, len(raw.Apps.HTTP.Servers))
	for name := range raw.Apps.HTTP.Servers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		server := raw.Apps.HTTP.Servers[name]
		scheme := listenScheme(server.Listen)
		walkRoutes(server.Routes, nil, scheme, accs, addWarning, seenWarnings)
	}
	if len(raw.Apps.HTTP.Servers) == 0 {
		addWarning("No HTTP servers were found in the Caddy config.")
	}
	sites := make([]Site, 0, len(accs))
	for _, acc := range accs {
		sites = append(sites, acc.buildSite())
	}
	sort.Slice(sites, func(i, j int) bool {
		if sites[i].Wildcard != sites[j].Wildcard {
			return !sites[i].Wildcard
		}
		return sites[i].Hostname < sites[j].Hostname
	})
	return sites, warnings, nil
}

func listenScheme(listen []string) string {
	if len(listen) == 0 {
		return "https"
	}
	hasHTTP := false
	hasHTTPS := false
	for _, addr := range listen {
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			if strings.HasSuffix(addr, ":80") {
				port = "80"
			} else if strings.HasSuffix(addr, ":443") {
				port = "443"
			}
		}
		switch port {
		case "80":
			hasHTTP = true
		case "443":
			hasHTTPS = true
		default:
			hasHTTPS = true
		}
	}
	if hasHTTPS || !hasHTTP {
		return "https"
	}
	return "http"
}

func walkRoutes(routes []caddyRoute, inherited []string, scheme string, accs map[string]*siteAcc, addWarning func(string), seenWarnings map[string]bool) {
	for _, route := range routes {
		rawHosts := routeHosts(route.Match, inherited)
		if len(rawHosts) == 0 {
			addWarning("A Caddy route without a host matcher was ignored.")
			continue
		}
		hosts := make([]string, 0, len(rawHosts))
		originals := map[string][]string{}
		for _, raw := range rawHosts {
			host, ok := normalizeHost(raw)
			if !ok {
				addWarning("A Caddy route contained an invalid hostname and was ignored.")
				continue
			}
			hosts = append(hosts, host)
			originals[host] = append(originals[host], strings.TrimSpace(raw))
		}
		if len(hosts) == 0 {
			continue
		}
		hosts = uniqueStrings(hosts)
		if len(route.Handle) == 0 {
			for _, host := range hosts {
				addEvent(accs, host, originals[host], scheme, "unknown", nil, "", addSiteWarning, seenWarnings)
			}
			continue
		}
		for _, handler := range route.Handle {
			walkHandler(handler, hosts, originals, scheme, accs, addWarning, seenWarnings)
		}
	}
}

func walkHandler(handler caddyHandler, hosts []string, originals map[string][]string, scheme string, accs map[string]*siteAcc, addWarning func(string), seenWarnings map[string]bool) {
	if len(handler.Routes) > 0 {
		walkRoutes(handler.Routes, hosts, scheme, accs, addWarning, seenWarnings)
		return
	}
	switch handler.Handler {
	case "subroute":
		return
	case "reverse_proxy":
		dials := make([]string, 0, len(handler.Upstreams))
		for _, upstream := range handler.Upstreams {
			dial := strings.TrimSpace(upstream.Dial)
			if dial != "" {
				dials = append(dials, dial)
			}
		}
		dials = uniqueStrings(dials)
		kind := "reverse_proxy"
		if len(dials) == 0 {
			kind = "unknown"
			addWarning("A reverse_proxy route has no upstreams.")
		}
		for _, host := range hosts {
			addEvent(accs, host, originals[host], scheme, kind, dials, "", addSiteWarning, seenWarnings)
		}
	case "file_server":
		for _, host := range hosts {
			addEvent(accs, host, originals[host], scheme, "static", nil, "", addSiteWarning, seenWarnings)
		}
	case "static_response":
		kinds, location := classifyStaticResponse(handler)
		for _, host := range hosts {
			addEvent(accs, host, originals[host], scheme, kinds, nil, location, addSiteWarning, seenWarnings)
		}
	case "redir":
		location := strings.TrimSpace(handler.To)
		if location == "" {
			location = strings.TrimSpace(handler.Location)
		}
		for _, host := range hosts {
			addEvent(accs, host, originals[host], scheme, "redirect", nil, location, addSiteWarning, seenWarnings)
		}
	default:
		if isPassthroughHandler(handler.Handler) {
			return
		}
		addWarning("An unknown Caddy handler was treated as unknown: " + handler.Handler)
		for _, host := range hosts {
			addEvent(accs, host, originals[host], scheme, "unknown", nil, "", addSiteWarning, seenWarnings)
		}
	}
}

func routeHosts(matches []caddyMatcher, inherited []string) []string {
	var hosts []string
	hasHostMatcher := false
	for _, match := range matches {
		if len(match.Host) > 0 {
			hasHostMatcher = true
			hosts = append(hosts, match.Host...)
		}
	}
	if hasHostMatcher {
		return hosts
	}
	if len(inherited) > 0 {
		return inherited
	}
	return nil
}

func classifyStaticResponse(handler caddyHandler) (string, string) {
	location := strings.TrimSpace(handler.Location)
	if location == "" {
		location = headerLocation(handler.Headers)
	}
	if handler.StatusCode == 301 || handler.StatusCode == 302 || handler.StatusCode == 303 || handler.StatusCode == 307 || handler.StatusCode == 308 || location != "" {
		return "redirect", location
	}
	return "static", ""
}

func headerLocation(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var headers map[string]json.RawMessage
	if err := json.Unmarshal(raw, &headers); err != nil {
		return ""
	}
	for key, value := range headers {
		if !strings.EqualFold(key, "Location") {
			continue
		}
		var single string
		if err := json.Unmarshal(value, &single); err == nil {
			return strings.TrimSpace(single)
		}
		var multiple []string
		if err := json.Unmarshal(value, &multiple); err == nil && len(multiple) > 0 {
			return strings.TrimSpace(multiple[0])
		}
	}
	return ""
}

func isPassthroughHandler(name string) bool {
	switch name {
	case "encode", "headers", "request_body", "rewrite", "uri", "vars", "templates", "map", "authentication", "metrics", "tracing", "logging", "request_header", "copy_response", "intercept", "invoke", "errors", "acme_server":
		return true
	}
	return false
}

func addSiteWarning(acc *siteAcc, message string) {
	if acc.warnings[message] {
		return
	}
	acc.warnings[message] = true
}

func addEvent(accs map[string]*siteAcc, host string, originals []string, scheme string, kind string, upstreams []string, redirect string, addWarning func(*siteAcc, string), seenWarnings map[string]bool) {
	acc, ok := accs[host]
	if !ok {
		acc = &siteAcc{
			site: Site{
				Hostname:       host,
				Wildcard:       strings.HasPrefix(host, "*."),
				Kind:           "unknown",
				Reachability:   "unknown",
				ConfigWarnings: []string{},
			},
			originals: map[string]bool{},
			warnings:  map[string]bool{},
		}
		accs[host] = acc
	}
	for _, original := range originals {
		if original != "" {
			acc.originals[original] = true
		}
	}
	if acc.scheme == "" || scheme == "https" {
		acc.scheme = scheme
	}
	acc.events = append(acc.events, routeEvent{kind: kind, upstream: upstreams, redirect: redirect})
}

func (acc *siteAcc) buildSite() Site {
	hasNonAutoRedirect := false
	for _, event := range acc.events {
		if event.kind == "redirect" && isAutoRedirect(acc.site.Hostname, event.redirect) {
			continue
		}
		hasNonAutoRedirect = true
		break
	}
	var active []routeEvent
	for _, event := range acc.events {
		if hasNonAutoRedirect && event.kind == "redirect" && isAutoRedirect(acc.site.Hostname, event.redirect) {
			continue
		}
		active = append(active, event)
	}
	kinds := map[string]bool{}
	var upstreams []string
	for _, event := range active {
		kinds[event.kind] = true
		upstreams = append(upstreams, event.upstream...)
	}
	upstreams = uniqueStrings(upstreams)
	site := acc.site
	site.Scheme = acc.scheme
	if site.Scheme == "" {
		site.Scheme = "https"
	}
	site.Upstreams = upstreams
	switch len(kinds) {
	case 0:
		site.Kind = "unknown"
	case 1:
		for kind := range kinds {
			site.Kind = kind
		}
	default:
		site.Kind = "mixed"
	}
	if len(active) > 1 {
		addSiteWarning(acc, "Multiple Caddy routes match this hostname; the route is marked ambiguous.")
	}
	originals := make([]string, 0, len(acc.originals))
	for original := range acc.originals {
		originals = append(originals, original)
	}
	sort.Strings(originals)
	site.OriginalHostname = strings.Join(originals, ", ")
	if len(acc.warnings) > 0 {
		warnings := make([]string, 0, len(acc.warnings))
		for warning := range acc.warnings {
			warnings = append(warnings, warning)
		}
		sort.Strings(warnings)
		site.ConfigWarnings = warnings
	}
	return site
}

func isAutoRedirect(host, location string) bool {
	if location == "" {
		return false
	}
	loc := strings.ToLower(strings.TrimSpace(location))
	lhost := strings.ToLower(host)
	if strings.Contains(loc, "{http.request.host}") || strings.Contains(loc, "{host}") {
		return true
	}
	if strings.HasPrefix(loc, "https://"+lhost) {
		return true
	}
	return false
}

func normalizeHost(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "", false
	}
	if strings.Contains(s, "://") || strings.ContainsAny(s, " \t\r\n/\\?#@") {
		return "", false
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	} else if strings.Count(s, ":") == 1 {
		parts := strings.SplitN(s, ":", 2)
		if _, err := strconv.Atoi(parts[1]); err == nil {
			s = parts[0]
		}
	}
	s = strings.TrimSuffix(s, ".")
	if s == "" {
		return "", false
	}
	if strings.Contains(s, "*") && !strings.HasPrefix(s, "*.") {
		return "", false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' || r == '*' {
			continue
		}
		return "", false
	}
	return s, true
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	result := make([]string, 0, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result
}
