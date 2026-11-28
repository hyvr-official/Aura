package logs

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const maxSearch = 200

var ErrJournalMissing = errors.New("journalctl is not available")

var unitPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.@:\\-]*$`)

var levels = []string{"Emergency", "Alert", "Critical", "Error", "Warning", "Notice", "Info", "Debug"}

var allowedLines = []int{100, 200, 500, 1000}

type Filter struct {
	Unit     string
	Search   string
	Priority int
	Lines    int
	Since    time.Time
	Until    time.Time
	Newest   bool
}

type Entry struct {
	Time       time.Time
	Priority   int
	Unit       string
	Identifier string
	PID        string
	Host       string
	Message    string
}

func (e Entry) Level() string {
	if e.Priority < 0 || e.Priority >= len(levels) {
		return "Info"
	}
	return levels[e.Priority]
}

func (e Entry) Class() string {
	switch {
	case e.Priority <= 3:
		return "danger"
	case e.Priority == 4:
		return "warning"
	case e.Priority <= 6:
		return "info"
	}
	return "secondary"
}

func ValidUnit(unit string) bool {
	return len(unit) <= 200 && unitPattern.MatchString(unit)
}

func NormalizeLines(lines int) int {
	for _, allowed := range allowedLines {
		if lines == allowed {
			return lines
		}
	}
	return 200
}

func NormalizeSearch(search string) string {
	search = strings.TrimSpace(search)
	if len(search) > maxSearch {
		search = search[:maxSearch]
	}
	return strings.ToValidUTF8(strings.ReplaceAll(search, "\x00", ""), "")
}

func command(args ...string) *exec.Cmd {
	if os.Geteuid() != 0 {
		args = append([]string{"sudo", "-n"}, args...)
	}
	return exec.Command(args[0], args[1:]...)
}

func available() error {
	if _, err := exec.LookPath("journalctl"); err != nil {
		return ErrJournalMissing
	}
	return nil
}

func run(args ...string) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	cmd := command(args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		message := strings.TrimSpace(stderr.String())
		if stdout.Len() == 0 && message == "" {
			return nil, nil
		}
		if stdout.Len() == 0 {
			return nil, fmt.Errorf("journalctl: %s", message)
		}
	}
	return stdout.Bytes(), nil
}

func Query(f Filter) ([]Entry, error) {
	if err := available(); err != nil {
		return nil, err
	}
	args := []string{"journalctl", "--no-pager", "-o", "json", "-n", strconv.Itoa(NormalizeLines(f.Lines))}
	if f.Newest {
		args = append(args, "--reverse")
	}
	if f.Unit != "" && ValidUnit(f.Unit) {
		args = append(args, "--unit="+f.Unit)
	}
	if f.Priority >= 0 && f.Priority <= 7 {
		args = append(args, "--priority="+strconv.Itoa(f.Priority))
	}
	if search := NormalizeSearch(f.Search); search != "" {
		args = append(args, "--grep="+search, "--case-sensitive=false")
	}
	if !f.Since.IsZero() {
		args = append(args, "--since=@"+strconv.FormatInt(f.Since.Unix(), 10))
	}
	if !f.Until.IsZero() {
		args = append(args, "--until=@"+strconv.FormatInt(f.Until.Unix(), 10))
	}
	out, err := run(args...)
	if err != nil {
		return nil, err
	}
	entries := []Entry{}
	scanner := bufio.NewScanner(bytes.NewReader(out))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var raw map[string]any
		if json.Unmarshal(line, &raw) != nil {
			continue
		}
		entries = append(entries, parseEntry(raw))
	}
	return entries, nil
}

func Units() []string {
	if available() != nil {
		return nil
	}
	out, err := run("journalctl", "--no-pager", "--field", "_SYSTEMD_UNIT")
	if err != nil {
		return nil
	}
	units := []string{}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && ValidUnit(line) {
			units = append(units, line)
		}
	}
	sort.Strings(units)
	return units
}

func parseEntry(raw map[string]any) Entry {
	entry := Entry{Priority: 6}
	if micro, err := strconv.ParseInt(text(raw["__REALTIME_TIMESTAMP"]), 10, 64); err == nil {
		entry.Time = time.UnixMicro(micro)
	}
	if priority, err := strconv.Atoi(text(raw["PRIORITY"])); err == nil {
		entry.Priority = priority
	}
	entry.Identifier = text(raw["SYSLOG_IDENTIFIER"])
	entry.Unit = text(raw["_SYSTEMD_UNIT"])
	if entry.Unit == "" {
		entry.Unit = entry.Identifier
	}
	entry.PID = text(raw["_PID"])
	entry.Host = text(raw["_HOSTNAME"])
	entry.Message = text(raw["MESSAGE"])
	return entry
}

func text(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case []any:
		data := make([]byte, 0, len(v))
		for _, item := range v {
			number, ok := item.(float64)
			if !ok {
				return ""
			}
			data = append(data, byte(number))
		}
		return strings.ToValidUTF8(string(data), "�")
	}
	return ""
}
