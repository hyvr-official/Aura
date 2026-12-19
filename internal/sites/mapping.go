package sites

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"aura/internal/services"
)

type ManualMapping struct {
	Service string `json:"service"`
	Label   string `json:"label"`
}

var envPortPattern = regexp.MustCompile(`(?i)\b[a-z0-9_]*port[a-z0-9_]*\s*=\s*["']?(\d{1,5})`)
var flagPortPattern = regexp.MustCompile(`(?i)--port(?:=|\s+)["']?(\d{1,5})`)
var addrPortPattern = regexp.MustCompile(`(?:[a-zA-Z0-9._-]+|\[[0-9a-fA-F:]+\]):(\d{1,5})(?:$|[\s"',;/)])`)
var barePortPattern = regexp.MustCompile(`(?:^|[\s"'=]):(\d{1,5})(?:$|[\s"',;])`)

func LoadManualMapping(path string) (map[string]ManualMapping, []string) {
	mappings := map[string]ManualMapping{}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return mappings, nil
		}
		return mappings, []string{"Cannot read sites mapping file: " + err.Error()}
	}
	if len(data) > 1<<20 {
		return mappings, []string{"Sites mapping file is too large and was ignored."}
	}
	var raw map[string]ManualMapping
	if err := json.Unmarshal(data, &raw); err != nil {
		return mappings, []string{"Sites mapping file is not valid JSON: " + err.Error()}
	}
	var warnings []string
	for host, entry := range raw {
		normalized, ok := normalizeHost(host)
		if !ok {
			warnings = append(warnings, "Sites mapping contains an invalid hostname: "+host)
			continue
		}
		mappings[normalized] = entry
	}
	return mappings, warnings
}

func LinkServices(sites []Site) []string {
	var warnings []string
	list, err := services.List()
	available := map[string]bool{}
	if err != nil {
		if !errors.Is(err, services.ErrSystemdMissing) {
			warnings = append(warnings, "Cannot list systemd services: "+err.Error())
		}
	} else {
		for _, service := range list {
			if service.Name == services.ProtectedName {
				continue
			}
			available[service.Name] = true
		}
	}
	manual, manualWarnings := LoadManualMapping(envDefault("AURA_SITES_CONFIG", "/etc/aura/sites.json"))
	warnings = append(warnings, manualWarnings...)
	servicePorts := map[string]map[int]bool{}
	if err == nil {
		for _, service := range list {
			if service.Name == services.ProtectedName {
				continue
			}
			content, loadErr := services.Load(service.Name)
			if loadErr != nil {
				continue
			}
			ports := extractPorts(content)
			if len(ports) > 0 {
				servicePorts[service.Name] = ports
			}
		}
	}
	for i := range sites {
		site := sites[i]
		entry, mapped := manual[site.Hostname]
		if mapped && strings.TrimSpace(entry.Service) != "" {
			name := strings.TrimSpace(entry.Service)
			switch {
			case !services.ValidName(name):
				addSiteWarningValue(&site, "Mapped service name is invalid: "+name)
			case name == services.ProtectedName:
				addSiteWarningValue(&site, "The Aura service cannot be managed from a site card.")
			case !available[name]:
				addSiteWarningValue(&site, "Mapped service is not installed or not available: "+name)
			default:
				site.ServiceName = name
				site.ServiceSource = "manual"
				site.ServiceLabel = strings.TrimSpace(entry.Label)
			}
			sites[i] = site
			continue
		}
		candidates := map[string]bool{}
		for _, upstream := range site.Upstreams {
			port := upstreamPort(upstream)
			if port <= 0 {
				continue
			}
			for serviceName, ports := range servicePorts {
				if ports[port] {
					candidates[serviceName] = true
				}
			}
		}
		if len(candidates) == 1 {
			for serviceName := range candidates {
				if available[serviceName] {
					site.ServiceName = serviceName
					site.ServiceSource = "inferred"
				}
			}
		} else if len(candidates) > 1 {
			addSiteWarningValue(&site, "Multiple systemd services match the upstream port; service not linked.")
		}
		sites[i] = site
	}
	sort.Strings(warnings)
	return warnings
}

func addSiteWarningValue(site *Site, message string) {
	for _, existing := range site.ConfigWarnings {
		if existing == message {
			return
		}
	}
	site.ConfigWarnings = append(site.ConfigWarnings, message)
}

func upstreamPort(dial string) int {
	dial = strings.TrimSpace(dial)
	if dial == "" || strings.HasPrefix(dial, "unix/") || strings.HasPrefix(dial, "unix:") {
		return 0
	}
	_, portText, err := net.SplitHostPort(dial)
	if err != nil {
		if strings.HasPrefix(dial, ":") {
			portText = strings.TrimPrefix(dial, ":")
		} else {
			return 0
		}
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port <= 0 || port > 65535 {
		return 0
	}
	return port
}

func extractPorts(content string) map[int]bool {
	ports := map[int]bool{}
	lines := joinContinuations(content)
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		parts := strings.SplitN(trimmed, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		if key != "ExecStart" && key != "Environment" && key != "WorkingDirectory" {
			continue
		}
		value := parts[1]
		for _, pattern := range []*regexp.Regexp{envPortPattern, flagPortPattern, addrPortPattern, barePortPattern} {
			for _, match := range pattern.FindAllStringSubmatch(value, -1) {
				if len(match) < 2 {
					continue
				}
				port, err := strconv.Atoi(match[1])
				if err == nil && port > 0 && port <= 65535 {
					ports[port] = true
				}
			}
		}
	}
	return ports
}

func joinContinuations(content string) []string {
	raw := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	var lines []string
	var current string
	for _, line := range raw {
		trimmedRight := strings.TrimRight(line, " \t")
		if strings.HasSuffix(trimmedRight, "\\") {
			current += strings.TrimSuffix(trimmedRight, "\\") + " "
			continue
		}
		lines = append(lines, current+line)
		current = ""
	}
	if current != "" {
		lines = append(lines, current)
	}
	return lines
}
